# OneVault

对标 **1Password 8 安全白皮书** 自研实现的零知识（Zero-Knowledge）密码管理器，采用 **Rust 安全内核 (`vault-core`) + Mozilla UniFFI (`vault-ffi`) + SwiftUI 原生客户端 (`apple/`)** 架构，首发支持 **macOS 14+** 与 **iOS 17+**。

---

## 核心特性

* **2SKD 双密钥派生（Two-Secret Key Derivation）**：结合用户记忆的 **Master Password**（`Argon2id` `19 MiB, t=2, p=1`，兼顾 OWASP 基线与 iOS AutoFill 扩展内存上限）与客户端本地生成的 **128-bit Secret Key**（`A3-XXXXXXXX-...` 含 32-bit SHA-256 校验和）混合派生出 256-bit `MUK`。
* **X25519 分层信封加密树与 O(1) 主密码轮换**：`MUK` 仅加密用户的 `X25519` 私钥，每个保险库拥有独立的 `VaultKey`；修改主密码只需 O(1) 重加密 32 字节私钥，无需重加密任何条目。
* **Overview / Details 隔离与结构化 AAD**：解锁后仅将无秘密的 `ItemOverview`（标题、域名、标签）解入内存用于毫秒级搜索；`ItemDetails`（密码、TOTP 种子、备注）按需单条解密并绑定 `(vault_id, item_id, revision)` 结构化 AAD 防替换篡改，析构时自动 `zeroize` 清零内存。
* **Apple 原生安全与 AutoFill 深度集成**：
  * **Secure Enclave Touch ID / Face ID 生物识别**：`.biometryCurrentSet` 保护 32 字节包装密钥，iOS AutoFill 扩展内绕过 Argon2id 实现 `< 5ms`、`< 12MB` 峰值内存瞬时解锁。
  * **抗钓鱼 URL / App 匹配引擎**：支持多级国别域名（`.co.uk` / `.com.cn`）、多租户托管隔离（防止 `bob.github.io` 填充 `alice.github.io`）及阻止 HTTPS 到 HTTP 降级填充。
  * **防窥探安全剪贴板**：macOS 附加 `org.nspasteboard.ConcealedType` / `TransientType` 并定时清空；iOS 启用 `.localOnly` + 自动过期销毁。
* **锁定态零知识多端同步**：内置传输层无关的密文增量引擎（配合 macOS/iOS `CKSyncEngine` 仅向 CloudKit Private DB 传输密文），支持在 **锁定状态下后台静默合入** 并把并发离线冲突自动归档至 `item_history`，保证 0 密码丢失。
* **开箱即用的迁移与工具链**：内置 RFC 6238 TOTP 动态口令、CSPRNG 密码 & Diceware 词组生成器、本地 Watchtower 安全审计（含 HIBP `k-Anonymity` SHA-1 前缀）、1Password 8 `.1pux` 无损导入器与 CLI 工具 `ov`。

---

## 工程目录结构

```text
onevault/
├── Cargo.toml                         # Rust Workspace (vault-core / vault-ffi / vault-cli)
├── crates/
│   ├── vault-core/                    # 零知识密码学核心、SQLite WAL 存储、TOTP、AutoFill、Sync、.1pux 导入
│   ├── vault-ffi/                     # Mozilla UniFFI Swift 桥接层与 uniffi-bindgen 工具
│   └── vault-cli/                     # 命令行工具 `ov`（本地管理与端到端自动化验证）
├── apple/
│   ├── project.yml                    # XcodeGen 工程描述 (macOS 14+ / iOS 17+ 主程序 + AutoFill 扩展)
│   ├── Generated/                     # 自动生成的 UniFFI Swift 绑定 (vault_ffi.swift / C Header / modulemap)
│   ├── Shared/                        # macOS & iOS 共享 SwiftUI 界面、Keychain、剪贴板、CloudKit 同步器
│   ├── macOS/                         # macOS Quick Access (NSPanel 全局悬浮搜索框)
│   └── AutoFillExtension/             # macOS & iOS ASCredentialProviderExtension 实现
├── scripts/
│   ├── verify-all.sh                  # 一键格式化检查、Clippy、全量单测、FFI 校验、CLI 端到端与磁盘零明文审计
│   ├── generate-swift-bindings.sh     # 生成最新 Swift UniFFI 绑定文件
│   └── build-xcframework.sh           # 在 macOS 上交叉编译打包 Universal OneVaultFFI.xcframework
└── docs/
    ├── ARCHITECTURE.md                # 系统架构与模块设计规范
    ├── SECURITY_MODEL.md              # 密码学原语、AAD 绑定与威胁模型
    ├── APPLE_BUILD_GUIDE.md           # XcodeGen、签名、CloudKit 与 AutoFill 启用指南
    └── ROADMAP.md                     # 五阶段演进路线图与后续规划
```

---

## 快速验证与本地运行

### 1. 运行全量自动化验证套件（Linux / macOS 通用）

```bash
cd onevault
./scripts/verify-all.sh
```

验证脚本将自动执行：
1. `cargo fmt --all -- --check` 格式校验
2. `cargo clippy --workspace --all-targets -- -D warnings` 零警告静态检查
3. `cargo test --workspace` 全量单元与集成测试（涵盖 2SKD、AEAD AAD 防替换、O(1) 主密码轮换、RFC 6238 官方测试向量、抗钓鱼 AutoFill、Mac/iPhone 离线并发同步冲突归档、`.1pux` 导入与 UniFFI 全流程）
4. 重新生成并校验 `apple/Generated/vault_ffi.swift` 关键导出符号
5. 真实 SQLite WAL 数据库上的 `ov` CLI 端到端冒烟测试 + 磁盘二进制零明文取证检查

### 2. 使用 `ov` CLI 体验

```bash
# 初始化加密数据库并生成 128-bit Secret Key
cargo run -p vault-cli -- init --db /tmp/demo.sqlite --email alice@example.com --master-password 'Master#2026!'

# 生成高熵随机密码 / Diceware 词组
cargo run -p vault-cli -- gen-password --length 24
cargo run -p vault-cli -- gen-passphrase --words 5
```

### 3. 构建 macOS & iOS 原生应用

请参考 [docs/APPLE_BUILD_GUIDE.md](docs/APPLE_BUILD_GUIDE.md) 在 Mac 上运行 `./scripts/build-xcframework.sh` 与 `xcodegen generate`。
