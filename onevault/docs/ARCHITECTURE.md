# OneVault 系统架构规范 (macOS & iOS)

OneVault 是对标 **1Password 8 核心安全白皮书** 设计的零知识（Zero-Knowledge）密码管理器实现，首发聚焦 **macOS 14+ 与 iOS 17+** 原生生态。

---

## 1. 核心架构分层

为兼顾 **密码学内存安全性**、**多进程扩展低内存占用** 与 **100% Apple 原生 UI 体验**，OneVault 放弃了桌面端 Electron 方案，采用 **Rust 核心引擎 (`vault-core`) + UniFFI Swift 绑定 (`vault-ffi`) + SwiftUI Multiplatform (`apple/`)** 三层架构：

```mermaid
flowchart TB
    subgraph AppleUI["Apple 原生宿主与系统扩展层 (Swift / SwiftUI)"]
        APP["OneVault 主应用 (macOS 三栏 + MenuBarExtra / iOS NavigationSplitView)"]
        QA["macOS Quick Access (NSPanel 全局悬浮搜索框)"]
        AF["AutoFill 扩展 (ASCredentialProviderExtension)"]
        KC["BiometricKeychainService (Secure Enclave .biometryCurrentSet)"]
        CB["SecureClipboardManager (macOS ConcealedType / iOS localOnly)"]
        CK["CloudKitSyncCoordinator (CKSyncEngine 密文增量传输)"]
    end

    subgraph FFI["跨语言桥接层 (crates/vault-ffi)"]
        UNIFFI["OneVaultClient (Mozilla UniFFI 线程安全 Swift 绑定)"]
    end

    subgraph Core["零知识核心引擎 (crates/vault-core, 100% Rust)"]
        SESS["VaultSession 状态机 (Locked / Unlocked, ZeroizeOnDrop)"]
        CRYPTO["2SKD (Argon2id + HKDF) / X25519 信封密钥树 / AES-256-GCM + AAD"]
        MATCH["防钓鱼 AutoFill 匹配器 (eTLD+1 & 多租户后缀隔离)"]
        TOTP_GEN["RFC 6238 TOTP / CSPRNG 密码与 Diceware 词组生成器"]
        WT["Watchtower 本地安全审计 & HIBP k-Anonymity"]
        IMP["1Password 8 (.1pux) 无损导入器"]
        SYNC["SyncEngine (支持锁定态后台合并与冲突历史归档)"]
        DB[("App Group 共享 SQLite (WAL 模式, 全密文存储)")]
    end

    APP --> UNIFFI
    QA --> UNIFFI
    AF --> UNIFFI
    APP --> KC
    AF --> KC
    APP --> CB
    AF --> CB
    APP --> CK
    CK --> UNIFFI

    UNIFFI --> SESS
    SESS --> CRYPTO
    SESS --> MATCH
    SESS --> TOTP_GEN
    SESS --> WT
    SESS --> IMP
    SESS --> SYNC
    SESS --> DB
```

---

## 2. 目录与模块职责映射

| 目录 / 模块 | 职责说明 |
| :--- | :--- |
| `crates/vault-core/src/crypto/` | 128-bit `SecretKey`（带 32-bit SHA-256 校验和）、`2SKD` (`Argon2id` + `HKDF`)、`X25519` ECIES 保险库密钥包裹、`AES-256-GCM` 带结构化 AAD、生物识别槽位封装 |
| `crates/vault-core/src/models/` | `ItemOverview`（无密敏感索引，解锁后驻留内存供毫秒级搜索）与 `ItemDetails`（高敏载荷，按需解密、实现了 `Drop` 自动 `zeroize` 清零）分离模型 |
| `crates/vault-core/src/storage/` | 基于 SQLite `WAL` 模式的持久化层，支持主 App 与 AutoFill 扩展跨进程并发访问，磁盘零明文 |
| `crates/vault-core/src/autofill/` | 抗钓鱼 URL 与 Apple Bundle ID 匹配引擎，支持多级国家域名（如 `.co.uk`, `.com.cn`）、多租户托管后缀隔离（如 `github.io`, `vercel.app`）及防 HTTPS->HTTP 降级填充 |
| `crates/vault-core/src/sync/` | 传输层无关的零知识增量同步引擎，支持在 **Vault 处于锁定状态** 时后台合入远端密文并将并发离线冲突自动归档至 `item_history` |
| `crates/vault-core/src/importer/` | 原生解析 1Password 8 导出的 `.1pux` 归档（`export.data`），无损迁移多保险库、登录项、TOTP、自定义字段与密码历史 |
| `crates/vault-ffi/` | 基于 `UniFFI` 导出 `OneVaultClient` 及值类型 Record，一键生成 Swift 代码与 C Header |
| `crates/vault-cli/` | 命令行工具 `ov`（对标 1Password `op` CLI），支持初始化、增删改查、TOTP、密码生成、Watchtower 审计、`.1pux` 导入与自动化验收 |
| `apple/` | macOS 14+ 与 iOS 17+ 共享 SwiftUI 工程源码、`ASCredentialProviderExtension`、`CKSyncEngine` 同步器、Secure Enclave Keychain 与防窥探剪贴板 |

---

## 3. 核心数据流设计

### 3.1 Overview 与 Details 分离解密流
1. **解锁阶段 (`unlock` / `unlock_with_biometric`)**：
   - 恢复 `MUK` -> 解密用户 `X25519` 私钥 -> 解封所有 `VaultKey` -> 仅解密每个条目的 `ItemOverview`（标题、域名列表、标签、是否含 TOTP）构建内存索引。
   - **此时所有密码、TOTP 种子、信用卡 CVV、私钥均仍以 `AES-256-GCM` 密文形态留在 SQLite 中**。
2. **查看或自动填充阶段 (`get_item_details` / `resolve_autofill_credential`)**：
   - 仅读取目标 `item_id` 一行记录的 `details_ciphertext`，校验 `(vault_id, item_id, revision, "details")` AAD 标签后解密。
   - 用完即随 Rust `ItemDetails::drop` 自动执行内存覆写清零（`zeroize`）。

### 3.2 锁定态后台静默同步流（macOS & iOS APNs Silent Push）
当 iPhone 或 Mac 在锁屏状态下收到 CloudKit 静默推送时：
1. `CloudKitSyncCoordinator` 拉取变更的 `CKRecord`（内含加密的 `EncryptedVaultRecord` 与 `EncryptedItemRecord`）。
2. 调用 `OneVaultClient.applySyncDeltaJson(...)` —— **无需解锁保险库，无需任何密钥参与**。
3. 若检测到双端离线同时修改了同一条目，通过确定性序 `(revision, updated_at, overview_ciphertext)` 选出全网唯一胜出版本，并将落败版本的原始密文完整转存至 `item_history` 表（`reason = "sync_conflict"`），确保 **双端最终强一致且 0 密码丢失**。
