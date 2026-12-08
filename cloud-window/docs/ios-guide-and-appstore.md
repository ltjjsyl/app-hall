# CloudWindow（云窗）iOS 客户端架构与 App Store 审核合规指南

## 1. iOS 工程分层架构 (`ios-app/`)

iOS 客户端基于 **Swift 6 + SwiftUI + UIKit + Apple 原生系统框架** 构建，拆分为可独立执行单元测试的 Swift Package 核心层与宿主应用/扩展层：

1. **`CloudWindowKit`（核心业务与密码学框架）**
   - `ZeroKnowledgeCrypto.swift`：基于 Apple `CryptoKit` 实现 `Curve25519`、`HKDF<SHA256>` 与 `AES.GCM`，零第三方密码学依赖。
   - `KeychainVault.swift`：利用 `SecAccessControlCreateWithFlags(..., .biometryCurrentSet)` 与 `LocalAuthentication` 将主密钥与本地快捷密码库硬件级绑定至 Face ID。
   - `PhoneNetworkExitNode.swift`：基于 `Network.framework` (`NWConnection`) 实现「用我的网络」手机真实 IP 反向出口节点。
   - `RelaySessionClient.swift`：`@Observable` 主线程响应式会话管理，驱动实时画面帧、触控指令与配对状态。

2. **`CloudWindowApp`（SwiftUI 界面与 UIKit 底层交互桥）**
   - `BrowserHomeView.swift`：按「待你接管（Needs You）」与「运行中（Active）」分组展示所有 Agent 浏览器及已同步登录的站点域名标签。
   - `TakeoverBrowserView.swift`：类 Safari 拇指操作底栏（地址栏、手机/桌面视口切换、键盘唤起、Face ID 填密码、「用我的网络」开关、一键「交还给 Agent」）。
   - `TouchScreencastCanvasView.swift`：将原生轻点与自然惯性滑动手势精准映射为云端 `393×852` 移动视口坐标，彻底消除远程桌面小鼠标。
   - `AutofillKeyboardBridge.swift`：攻克远程流化浏览器的两大输入难题（中文拼音输入法组词与跨域名系统密码库调起）。
   - `AgentTakeoverLiveActivity.swift` & `StoreKitManager.swift`：灵动岛/锁屏实时活动（`ActivityKit`）与 `StoreKit 2` 原生内购。

3. **`NotificationServiceExtension`（富媒体加密推送扩展）**
   - 收到 `interruption-level: time-sensitive` 接管推送时，在扩展沙盒内通过共享 Keychain Group 解密网页快照，直接在锁屏通知展示当前卡住的登录框或验证码画面。

---

## 2. 两大关键 iOS 原生工程难点解析

### 2.1 远程画面如何无缝支持中文输入法与 Apple Passwords / 1Password？
- **中文拼音输入法（IME `markedTextRange` 处理）**：
  当用户在 iOS 拼音键盘输入 `nihao` 时，系统会在候选词未确认前多次触发 `editingChanged`。`AutofillKeyboardBridge` 严格检查 `sender.markedTextRange == nil`，仅在用户选词上屏（Committed）后才提取文本清空缓冲并通过 CDP `Input.insertText` 注入云端浏览器，同时由 `BackspaceAwareTextField` 拦截空缓冲退格键发送 `Backspace`。
- **调用系统密码库（Apple 密码 / 1Password / Bitwarden）**：
  第三方 App 无法静默读取其他域名（如 `github.com`）的 Keychain，但 `AutofillKeyboardBridge` 挂载了一对配置了 `textContentType = .username` 与 `.password` 的隐藏 `UITextField`。当云端聚焦密码框或用户点击「填充密码」时，聚焦该密码域即可唤起 iOS 跨进程系统密码自动填充条/面板；用户刷 Face ID 选定任意站点账密后，桥接层立即在内存中用目标浏览器的一次性 `X25519` 公钥加密发出，并在同一事件循环内擦除 `UITextField.text` 明文。

### 2.2 「用我的网络」为何不需要申请 VPN 权限（`NEPacketTunnelProvider`）？
- iOS 的 `NEPacketTunnelProvider` 用于劫持**本机其他 App** 的出站流量，个人或普通商业账号申请该特殊 Entitlement 审核极严。
- CloudWindow 的流量方向恰好相反：是**云端浏览器借用 iPhone 发起出站 TCP 连接**。因此 iPhone 仅需通过已建立的出站 WebSocket 接收 `tunnel:open (host, port)`，然后调用完全公开、无需任何特殊权限的 `NWConnection(host:port:using: .tcp)` 直接出站即可，DNS 解析与出口 IP 均为 iPhone 当前真实的 5G / 家庭宽带网络。

---

## 3. App Store 审核合规避坑清单

1. **Guideline 2.1（审核测试可用性）**：
   审核员没有预配好的 Claude Code 云服务器。`BrowserHomeView` 在空状态下内置了 **「体验沙盒云窗」** 一键入口，提交审核时配置一台只读/沙盒演示云浏览器即可让审核员完整验证触控、键盘与网络开关。
2. **Guideline 2.5.4（后台多任务合规）**：
   `CloudWindowApp.swift` 监听 `scenePhase`：前台开启「用我的网络」时临时禁用自动锁屏（`isIdleTimerDisabled = true`），退入后台时仅调用标准 `beginBackgroundTask` 平滑排空在途请求（约 30 秒），超时后由中继自动通知云端守护进程回退直连，**绝不滥用无声音频、定位或 VoIP 后台保活**。
3. **Guideline 3.1.1（应用内购买）**：
   多浏览器并发解锁与托管云浏览器预付费分钟包均通过 `StoreKitManager.swift`（`StoreKit 2`）结算。
4. **控制端与被控真机严格分离**：
   上架 App Store 的客户端仅作为**观看与接管控制器（Controller）**；若后续扩展「让 Agent 控制用户闲置手机」，Android 被控端通过独立无线调试 APK 分发，iOS 被控端通过桌面端开发者签名工具（`WebDriverAgent`）安装，确保主 App 100% 符合 App Store 沙盒规范。
