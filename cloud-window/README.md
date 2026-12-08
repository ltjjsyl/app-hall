# CloudWindow（云窗）

把所有 AI Agent（Claude Code、Codex、Cursor、自有云服务器）的云浏览器统一收进你的 iPhone：**一处登录、处处端到端加密同步**，需要人工接管时推送直达手机，**原生手机排版直接触控（告别远程桌面小鼠标）**，支持 **Face ID 调用 Apple 密码 / 1Password 一次性密钥填充**，并可一键开启 **「用我的网络」** 让云浏览器通过你的 iPhone 真实网络出站以规避机房 IP 风控。

---

## 目录结构

```text
cloud-window/
├── README.md                         # 快速上手、架构总览与验证指南
├── package.json                      # Monorepo 工作区与构建/测试脚本
├── crates/
│   └── crypto-core/                  # Rust 零知识加密核心库 (支持 C-FFI / UniFFI 跨端复用)
├── packages/
│   ├── shared/                       # 跨包协议定义与字节级兼容 X25519/HKDF/AES-256-GCM 实现
│   ├── relay-server/                 # 零知识中继与控制平面、按分钟计费托管池、/install.md 与手机模拟器预览
│   └── agent-daemon/                 # Headless Chrome CDP 守护进程、动态 SOCKS5 手机网络代理、CLI 与 MCP Server
├── ios-app/                          # 原生 Swift 6 / SwiftUI + UIKit iOS 客户端与 CloudWindowKit
│   ├── Package.swift                 # SwiftPM 核心包与 XCTest 单元测试
│   ├── project.yml                   # XcodeGen 工程配置 (含主 App 与富媒体推送解密扩展)
│   ├── Sources/CloudWindowKit/       # CryptoKit 零知识加密、Face ID Keychain、NWConnection 出口节点与会话客户端
│   ├── Sources/CloudWindowApp/       # 首页卡片、手机视口触控画布、输入法/密码库桥接、灵动岛与 StoreKit 2
│   └── Sources/NotificationServiceExtension/
├── docs/
│   ├── architecture.md               # 系统架构、协议状态机与并发租约设计
│   ├── security-and-crypto.md        # 零知识安全模型与跨语言字节级加密规范
│   └── ios-guide-and-appstore.md     # iOS 架构详解与 App Store 审核合规指南
└── tests/
    └── e2e-verify.mjs                # 基于真实 Headless Chrome 的 7 阶段端到端自动化验证套件
```

---

## 快速构建与全链路自动化验证

环境要求：Node.js 22+、Rust（`cargo`）、本地安装的 Google Chrome / Chromium（自动检测 `/usr/bin/google-chrome` 或通过 `CHROME_PATH` 指定）。

```bash
# 1. 安装依赖
npm install

# 2. 编译 TypeScript 工作区 + 运行 Rust 加密核心单测 + 运行真实 Chrome 7 大端到端测试
npm test
```

`npm test` 会自动执行以下完整真机级验证：
1. **跨语言加密向量一致性校验**：验证 Rust `crypto-core`、Node.js `node:crypto`、浏览器 `WebCrypto` 与 iOS Swift `CryptoKit` 的 `AES-256-GCM` 组合密文盒与 AAD 防篡改绑定字节级完全一致。
2. **一句话安装指南与零知识配对**：拉起中继服务，校验 `/install.md`，通过 6 位配对码与 `X25519 + HKDF-SHA256` 将 iPhone 本地主密钥（`AMK`）端到端下发给 Agent #1（Claude Code）。
3. **手机视口（`393×852`）渲染与 MCP 登录墙识别**：驱动真实 Headless Chrome 访问移动版登录页，通过 MCP `browser_snapshot` 识别密码框与交互元素。
4. **人工接管（HITL）、推送通知、触控焦点同步与一次性密钥密码填充**：调用 `browser_request_takeover` 锁定 Agent 写操作并触发 `time-sensitive` 附截图推送；手机端订阅实时画面帧、点击输入框唤醒原生邮箱键盘元数据、使用目标浏览器内存中的一次性 `X25519` 公钥加密填入密码并防重放；点击「交还给 Agent」自动解除 MCP 阻塞，并审计中继内存确认 **0 明文密钥/密码/Cookie/JWT 泄露**。
5. **一处登录、处处登录**：全新配对并启动独立进程与空白目录的 Agent #2（Codex），不经过登录页直接打开受保护后台 `/dashboard`，验证 `HttpOnly Cookie` 与 `localStorage` SPA 令牌均在首屏自动解密就绪。
6. **「用我的网络」动态反向 SOCKS5 隧道**：不重启 Chrome 在线开启开关，验证流量通过手机出口节点 IP（`127.0.0.2`）出站且远端域名在手机侧完成 DNS 解析（零本地 DNS 泄露）。
7. **按需托管云浏览器池与按分钟计费**：通过 MCP 一键拉起预加载加密登录态的托管云浏览器，关闭后精准核销预付费分钟额度。

---

## 本地交互体验（Relay + iPhone Web 预览器 + Agent CLI / MCP）

### 1. 启动零知识中继与 iPhone 预览控制台

```bash
npm run build
PORT=8787 npm run start:relay
```

- 在浏览器打开 `http://127.0.0.1:8787/app` 即可看到基于原生 `WebCrypto` 的交互式 iPhone 控制器模拟器。
- Agent 接入文档地址：`http://127.0.0.1:8787/install.md`。

### 2. 配对并启动 Agent 云浏览器或 MCP Server

```bash
# 第一步：发起配对（终端输出 6 位配对码，在 iPhone App 或 /app 页面点击「+ 配对 Agent」授权）
CLOUD_WINDOW_RELAY=http://127.0.0.1:8787 CLOUD_WINDOW_AGENT="Claude Code" npx cloudwin pair

# 第二步（方式 A）：作为独立云浏览器守护进程运行
npx cloudwin daemon https://github.com/login

# 第二步（方式 B）：接入 Claude Code / Codex / Cursor 作为标准 stdio MCP Server
claude mcp add cloud-window -- env CLOUD_WINDOW_RELAY=http://127.0.0.1:8787 npx cloudwin mcp
```

---

## 原生 iOS 客户端构建指南（macOS + Xcode 16+）

```bash
# 进入 ios-app 目录后：
# 1. 运行 CloudWindowKit 核心加密与协议单元测试
swift test --package-path ios-app

# 2. 使用 XcodeGen 生成 Xcode 工程并真机运行（需修改 project.yml 中的 bundleIdPrefix 为你的开发者团队域名）
xcodegen generate --spec ios-app/project.yml
```

详细文档请参阅：
- [系统架构与协议详解](docs/architecture.md)
- [零知识安全模型与跨端加密规范](docs/security-and-crypto.md)
- [iOS 客户端架构与 App Store 审核合规指南](docs/ios-guide-and-appstore.md)
