# CloudWindow（云窗）零知识安全模型与跨端加密规范

## 1. 威胁模型（Threat Model）

CloudWindow 假设**云端中继服务器（Relay Server）与对象存储是「诚实但好奇」甚至可能被攻击者拖库的不可信基础设施（Untrusted Relay）**。因此系统强制满足以下三条安全不变量：

1. **主密钥零上云**：账户主密钥（`AMK`, 256-bit）仅在用户的 iPhone 本地生成并保存在 iOS Keychain（受 Secure Enclave / 生物识别保护），仅在用户显式输入 6 位配对码并经 Face ID 授权时通过端到端 `X25519 ECDH` 派生密钥封装下发给受信任的 Agent 守护进程。
2. **登录态全密文存储**：同步到云端 Vault 的浏览器认证快照（包含 `HttpOnly Cookies` 与 `localStorage` 令牌）始终使用 `AMK` 执行 `AES-256-GCM` 认证加密，且在 AAD（附加认证数据）中强绑定 `accountId` 与单调递增的 `version`，防止跨账户替换与旧版本回滚攻击。
3. **一次性密钥密码填充（Forward-Secret One-Time Fill）**：用户在 iPhone 通过 Face ID 从 Apple 密码或 1Password 选出凭据后，**不使用长期密钥**，而是使用目标云浏览器在内存中临时生成的**单次 `X25519` 公钥**加密。目标浏览器一旦解密填表，立即销毁内存中的对应私钥（`OneTimeFillSlot` 单次消费机制），即使录制了完整中继流量也无法重放或事后解密。

---

## 2. 跨语言字节级兼容加密规范（Rust / Swift CryptoKit / Node.js / WebCrypto）

为了避免不同语言密码学库封装格式不一致，CloudWindow 所有端侧模块严格统一采用标准 IETF 原语与字节布局：

### 2.1 基础编码与组合密文盒（Combined SealedBox）
- **二进制编码**：全部采用 **Base64URL 无填充（RFC 4648 Section 5, unpadded）**。
- **`AES-256-GCM` 密文盒布局**：
  ```text
  +--------------------+------------------------+----------------------+
  |  Nonce (12 Bytes)  |  Ciphertext (N Bytes)  |  Auth Tag (16 Bytes) |
  +--------------------+------------------------+----------------------+
  ```
  该布局与 Apple iOS 原生 `CryptoKit.AES.GCM.SealedBox.combined` 完全一致，无需任何字节重排即可在以下四套实现间互解：
  - **Rust 核心**：`crates/crypto-core/src/lib.rs`
  - **iOS 原生**：`ios-app/Sources/CloudWindowKit/Crypto/ZeroKnowledgeCrypto.swift`
  - **Node.js 守护进程**：`packages/shared/src/crypto.ts`
  - **浏览器 Web 预览器**：`packages/relay-server/src/web-simulator-html.ts` (`window.crypto.subtle`)

### 2.2 三大核心加密流程参数

| 流程 | 密钥协商 / 来源 | HKDF-SHA256 `salt` | HKDF-SHA256 `info` | AES-256-GCM `AAD` |
| :--- | :--- | :--- | :--- | :--- |
| **1. 登录态快照加密 (`sealProfile`)** | 直接使用 32B `AMK` | 无 | 无 | `UTF8("cloud-window:profile:v1:<accountId>:<version>")` |
| **2. 配对主密钥下发 (`wrapAmkForDaemon`)** | `X25519(iphone_eph_priv, daemon_pub)` | `UTF8(pairingCode)` | `UTF8("cloud-window/v1/pairing-amk-wrap")` | `daemon_pub (32B) \|\| iphone_eph_pub (32B)` |
| **3. 一次性密码填充 (`sealOneTimeFill`)** | `X25519(iphone_eph_priv, browser_otk_pub)` | `browser_otk_pub (32B)` | `UTF8("cloud-window/v1/one-time-password-fill")` | `UTF8(browserId)` |

---

## 3. 自动化安全审计验证

在 `tests/e2e-verify.mjs` 的第 4 步与第 7 步中，测试套件对 `CloudWindowRelayServer` 的内存数据库（`encryptedVault`）以及全量网络收发报文（`wireAuditSamples`）执行了黑盒字符串扫描审计，断言以下四项敏感数据在中继侧出现次数严格为 **0**：
1. 账户主密钥 `AMK`
2. Face ID 自动填充的用户密码明文
3. 登录后网站下发的 `HttpOnly` Session Cookie 值
4. 网页写入 `localStorage` 的 SPA JWT 令牌
