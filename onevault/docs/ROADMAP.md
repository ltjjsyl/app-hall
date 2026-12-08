# OneVault 分阶段实施路线图与当前进度

本文档记录对标 1Password 的五阶段自研实施路线图及当前工程状态。

---

## 总体进度概览

| 阶段 | 核心目标 | 当前状态 | 关键产出 |
| :--- | :--- | :--- | :--- |
| **Phase 1** | 密码学内核 (`2SKD` + `X25519` + `AES-256-GCM`) 与 SQLite WAL 密文库 | **已完成 & 已验证** | `crates/vault-core` 全量实现 + 15 项单元/集成测试 + 零明文落盘验证 |
| **Phase 2** | UniFFI Swift 桥接 + macOS/iOS 原生主应用 MVP | **核心代码与 FFI 已就绪** | `crates/vault-ffi` + `apple/Generated/vault_ffi.swift` + `apple/Shared` + `apple/macOS` |
| **Phase 3** | 零知识多端同步 (`CKSyncEngine`) & 1Password `.1pux` 导入 | **已完成 & 已验证** | `sync/engine.rs`（锁定态合并 + 冲突归档）+ `CloudKitSyncCoordinator.swift` + `.1pux` 解析导入 |
| **Phase 4** | 系统级自动填充扩展 (`ASCredentialProviderExtension`) | **核心引擎与扩展代码已就绪** | `autofill/matcher.rs`（抗钓鱼 `eTLD+1` & 多租户隔离）+ `CredentialProviderViewController.swift` |
| **Phase 5** | Passkeys (WebAuthn)、浏览器插件、macOS SSH Agent、Watchtower HIBP | **规划与基础能力预留** | Watchtower 本地审计与 HIBP `k-Anonymity` 前缀已实现；Passkeys/SSH Agent 见下文规划 |

---

## Phase 5 后续演进细项

1. **Passkeys (WebAuthn / FIDO2)**
   - 在 `vault-core` 增加 `P-256` (`p256` crate) 通行密钥生成、RP ID 绑定签名与 `signCount` 管理。
   - 在 `CredentialProviderViewController` 实现 `provideCredentialWithoutUserInteraction(for: ASPasskeyCredentialIdentity)` 与 `prepareInterface(forPasskeyRegistration:)`。
2. **macOS 内置 SSH Agent (`SSH_AUTH_SOCK`)**
   - 在 `crates/vault-core` 增加 `Ed25519` SSH 密钥对生成与 `RFC 4253` 公钥格式编码。
   - 新增独立守护进程 `onevault-ssh-agent` 监听 `~/.onevault/agent.sock`，每次 `SSH_AGENTC_SIGN_REQUEST` 通过 XPC 唤起主 App 弹出 Touch ID 确认。
3. **浏览器扩展联动 (Chrome / Arc / Firefox MV3)**
   - 基于 `crates/vault-cli` 扩展 Native Messaging Host，与主 App 共享会话解锁态并提供网页内联填充浮层。
4. **自建零知识同步适配器 (`SelfHostedSyncAdapter`)**
   - 复用现有的 `AccountBootstrapRecord` 与 `SyncDeltaBundle` JSON 协议，对接自建 Rust/Go + PostgreSQL 或 S3/WebDAV 同步后端，实现脱离 iCloud 的跨平台（Linux/Windows/Android）支持。
