# OneVault 安全与密码学威胁模型 (Security Model)

本文档定义 OneVault 的密码学原语参数、密钥层级关系以及针对典型攻击面的防御机制。

---

## 1. 威胁假设 (Threat Model)

1. **云同步基础设施不可信（Untrusted Cloud）**：假设云端存储（CloudKit Private Database、S3 或自建同步服务器）可能被完整拖库，或尝试替换、回滚密文记录。
2. **本地磁盘离线取证（At-Rest Disk Inspection）**：假设攻击者获取了设备中未解锁状态的 `onevault.sqlite` 及其 `-wal` 日志文件。
3. **钓鱼域名与协议降级诱导（Phishing & Protocol Downgrade）**：恶意网页通过形似域名（`evil-github.com`）、多租户同后缀兄弟子域（`attacker.github.io` 试图读取 `victim.github.io`）或明文 HTTP 劫持诱导自动填充。
4. **第三方剪贴板监听与跨设备广播**：桌面剪贴板历史工具记录复制过的密码，或 iOS Universal Clipboard 将密码通过蓝牙/Wi-Fi 广播至附近设备。

---

## 2. 密码学原语与密钥派生规范

### 2.1 Secret Key 结构 (`A3-XXXXXXXX-XXXXXXXX-XXXXXXXX-XXXXXXXX`)
* **熵源**：操作系统密码学安全随机数生成器（`OsRng`），固定 **128-bit（16 字节）** 纯随机熵。
* **完整性校验**：附加 `SHA-256("onevault-secret-key-checksum-v1" || entropy)` 的前 **4 字节（32-bit）** 校验和，合并为 20 字节后采用无填充大写 `Base32` 编码为 32 个字符，前缀版本标识 `A3-`。
* **作用**：在进入耗时的 `Argon2id` 计算前即可在微秒级拦截 99.99999998% 的人工输入笔误；同时确保即使云端数据库与盐值完全公开，攻击者离线暴力猜解弱主密码在数学上不可行（至少需穷举 $2^{128}$ 密钥空间）。

### 2.2 双密钥派生 (2SKD: Two-Secret Key Derivation)
给定用户输入的主密码 $P$、客户端 `SecretKey` 熵 $K_{\text{sk}}$、账户随机盐 $S$（32 字节）与账户唯一标识 $\text{ID}_{\text{acc}}$：

$$S_{\text{argon}} = \text{HKDF-SHA256}(\text{salt}=\text{"onevault-2skd-salt-v1"}, \text{ikm}=S, \text{info}=\text{ID}_{\text{acc}})[0..16]$$

$$K_{\text{pw}} = \text{Argon2id}(P, S_{\text{argon}}, m=19456\text{ KiB}, t=2, p=1)$$

$$K_{\text{sk\_stream}} = \text{HKDF-SHA256}(\text{salt}=S, \text{ikm}=K_{\text{sk}}, \text{info}=\text{"onevault-2skd-secret-key-v1"})$$

$$\text{MUK} = \text{HKDF-SHA256}(\text{salt}=S, \text{ikm}=K_{\text{pw}} \oplus K_{\text{sk\_stream}}, \text{info}=\text{"onevault-muk-v1"})$$

* **为什么默认采用 19 MiB (`19456 KiB, t=2, p=1`)？**
  该参数符合 OWASP Password Storage Cheat Sheet 对 Argon2id 的推荐安全基线，同时严格控制在 iOS `ASCredentialProviderExtension`（系统硬上限约 48~60 MB）安全水位内，确保同一账户在 macOS 与 iOS 扩展降级输入主密码时可确定性派生出完全一致的 `MUK` 而不会触发 OOM 崩溃。

### 2.3 信封加密与结构化 AAD 防篡改绑定
所有对称加密统一使用 **`AES-256-GCM`**（每次加密由 `OsRng` 生成全新 96-bit Nonce，输出格式 `[0x01 || Nonce(12B) || Ciphertext || Tag(16B)]`），并强制绑定结构化 **AAD (Additional Authenticated Data)**：

| 加密对象 | 加密密钥 | AAD 绑定上下文格式 | 防御的攻击类型 |
| :--- | :--- | :--- | :--- |
| 用户 `X25519` 私钥 | `MUK` | `onevault:v1:user_privkey:{account_id}` | 跨账户私钥移植替换 |
| 生物识别包裹的 `MUK` | `BiometricKey` (Keychain) | `onevault:v1:biometric_muk:{account_id}:{slot_id}` | 跨槽位密文重放 |
| 保险库对称密钥 `VaultKey` | `X25519` ECIES 临时会话密钥 | `onevault:v1:vault_key:{vault_id}` | 保险库密钥张冠李戴 |
| 保险库元数据 (`VaultMetadata`) | `VaultKey` | `onevault:v1:vault_meta:{vault_id}:rev:{revision}` | 保险库名称篡改与版本回滚 |
| 条目概览 (`ItemOverview`) | `VaultKey` | `onevault:v1:item_overview:{vault_id}:{item_id}:rev:{revision}` | 将 Overview 与 Details 互换、跨条目密文拼接 |
| 条目敏感详情 (`ItemDetails`) | `VaultKey` | `onevault:v1:item_details:{vault_id}:{item_id}:rev:{revision}` | 恶意云端将条目 A 的密码替换到受控域名条目 B 下骗取自动填充 |

---

## 3. 内存驻留与生命周期保护

1. **自动清零 (`ZeroizeOnDrop`)**：`SecretKey`、`MasterUnlockKey`、`VaultKey`、`UserKeyPair`、AEAD 解密缓冲区 `Zeroizing<Vec<u8>>` 以及 `ItemDetails` 全部实现析构自动清零。
2. **锁定态零密钥残留**：调用 `VaultSession::lock()`（在 macOS 屏幕休眠、会话挂起、菜单栏手动上锁，或 iOS 退入后台、AutoFill 填充完成瞬间自动触发）会立即销毁 `UnlockedState`，擦除内存中所有密钥与 `ItemOverview` 缓存。
3. **HIBP 零泄密检测 (`k-Anonymity`)**：`hibp_k_anonymity_hash` 仅提取密码 `SHA-1` 摘要的前 5 位十六进制字符用于远端范围查询，完整哈希与明文密码绝不离开本地进程。
