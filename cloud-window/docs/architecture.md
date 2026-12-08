# CloudWindow（云窗）系统架构与协议设计

## 1. 架构全景

CloudWindow 将分散在不同云环境中的无头 Chromium 实例抽象为统一的「移动端原生视口会话」，由四个核心子系统协同工作：

```mermaid
flowchart TB
    subgraph AgentVM["Agent 云主机 / 容器"]
        MCP["MCP Server / CLI (cloudwin)"]
        Daemon["CloudWindowDaemon"]
        Socks["DynamicSocks5Proxy (127.0.0.1)"]
        Chrome["Headless Chrome (393x852 Mobile Viewport)"]
        MCP <--> Daemon
        Daemon <-->|"Raw CDP WebSocket"| Chrome
        Chrome -->|"ATYP=DOMAINNAME"| Socks
        Socks <--> Daemon
    end

    subgraph RelayPlane["零知识中继与控制面 (relay-server)"]
        PairAPI["设备配对 API (/api/pair/*)"]
        VaultAPI["密文登录态仓库 (/api/vault/*)"]
        PoolAPI["按分钟计费托管池 (/api/pool/*)"]
        WSHub["实时多路复用网关 (/ws/daemon & /ws/controller)"]
    end

    subgraph iPhoneClient["iPhone 原生客户端 (ios-app) / Web 预览器"]
        HomeUI["分组控制台 (Needs You / Active)"]
        Canvas["TouchScreencastCanvasView"]
        InputBridge["AutofillKeyboardBridge (IME + Passwords)"]
        ExitNode["PhoneNetworkExitNode (NWConnection)"]
    end

    Daemon <-->|"WSS"| WSHub
    Daemon <-->|"AES-256-GCM 密文"| VaultAPI
    iPhoneClient <-->|"WSS"| WSHub
    iPhoneClient <-->|"X25519 密钥封装"| PairAPI
    ExitNode -->|"手机蜂窝 5G / 家庭宽带"| Internet["目标网站"]
```

---

## 2. 人工接管（HITL）状态机设计

每个浏览器实例严格维护四态状态机，确保 **Agent 自动化操作与人类触控接管绝不发生 DOM 竞态冲突**：

```mermaid
stateDiagram-v2
    [*] --> IDLE: Daemon 启动并拉取解密登录态
    IDLE --> AGENT_ACTIVE: Agent 调用 browser_navigate / click / type
    AGENT_ACTIVE --> NEEDS_YOU: Agent 调用 browser_request_takeover(reason)
    NEEDS_YOU --> USER_TAKEOVER: iPhone 打开视图 (takeover:claim)
    IDLE --> USER_TAKEOVER: 用户主动从首页点开观看/操作
    AGENT_ACTIVE --> USER_TAKEOVER: 用户主动抢占接管
    USER_TAKEOVER --> AGENT_ACTIVE: 点击「交还给 Agent」(自动加密上传新登录态并唤醒阻塞的 MCP 调用)
```

- **写锁保护**：当状态处于 `NEEDS_YOU` 或 `USER_TAKEOVER` 时，`CloudWindowDaemon` 拒绝来自 Agent 的所有变更类指令（`navigate`、`click`、`type`），避免用户正在输入密码或点选验证码时被 Agent 跳转覆盖。
- **交还即同步**：用户点击「交还给 Agent」时，Daemon 先执行 `syncProfileToVault()` 将最新认证状态（`HttpOnly Cookies` + `localStorage`）用 `AMK` 加密上传并广播 `profile:updated_notify`，随后才解除 MCP 工具的 Promise 阻塞，保证当前 Agent 与所有并发 Agent 立即共享最新登录态。

---

## 3. 登录态跨实例同步与并发冲突控制

### 3.1 `HttpOnly Cookies` + `localStorage` 首屏同步注入
现代 Web 应用（如 GitHub、Stripe、Clerk、Supabase、Notion）同时依赖 `HttpOnly` 会话 Cookie 与 `window.localStorage` 中的 JWT：
1. **Cookie 级同步**：通过 CDP `Network.getAllCookies` 全量导出，新实例启动或热更新时通过 `Network.setCookies` 直接写入浏览器 Cookie Jar（无需先打开目标域名）。
2. **`localStorage` 首屏预热**：通过 CDP `Page.addScriptToEvaluateOnNewDocument` 注册按 `location.origin` 索引的同步预加载脚本，在目标网页自身的任何前端框架脚本（React / Next.js）执行**之前**完成 `localStorage.setItem` 注入，实现首次访问受保护路由即刻处于已登录态。

### 3.2 Origin Lease（单站点刷新租约）
当多个并发 Agent 同时持有同一个采用 **OAuth2 Refresh Token Rotation（刷新令牌单次轮换防重放）** 的站点登录态时，若两台机器在同一秒各自刷新过期令牌，认证服务器会判定令牌重放并吊销整个会话族。
- 中继面提供 `POST /api/vault/lease`（30 秒短租约）：浏览器执行敏感令牌刷新前可按 `accountId + domain` 申请互斥租约；刷新完成后立即上传新版本 Profile 并通过 `profile:updated_notify` 推送给其余在线浏览器热加载。

---

## 4. 「用我的网络」零重启、零 DNS 泄露反向代理链路

1. Chrome 启动时固定挂载本地 `127.0.0.1:<ephemeral>` 的 `DynamicSocks5Proxy`，并配置：
   - `--proxy-server=socks5://127.0.0.1:<port>`
   - `--proxy-bypass-list=<-loopback>`
   - `--host-resolver-rules=MAP * ~NOTFOUND , EXCLUDE 127.0.0.1`
2. 由于禁止了 Chromium 本地 DNS 解析，Chromium 会将所有目标主机名封装在 **SOCKS5 `ATYP = 0x03 (DOMAINNAME)`** 报文中交给本地代理：
   - **开关关闭时**：`DynamicSocks5Proxy` 直接在云主机本地发起 `net.createConnection` 出站。
   - **开关开启时**：`DynamicSocks5Proxy` 生成唯一 `streamId`，通过 WebSocket 隧道发送 `tunnel:open { host, port }` 至用户的 iPhone；iPhone 端 `PhoneNetworkExitNode` 调用系统 `NWConnection` 在手机蜂窝/家庭宽带网络中完成 DNS 解析与 TCP 三次握手，双向透传原始 TLS 字节流（中继与手机端均不解密 HTTPS 内容）。
