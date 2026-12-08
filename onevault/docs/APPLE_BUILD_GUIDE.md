# macOS & iOS 构建与系统扩展集成指南

本指南说明如何在 Apple Silicon / Intel Mac 上编译 Rust 通用 `XCFramework`，生成 Xcode Multiplatform 工程，并在 macOS 14+ 与 iOS 17+ 真机/模拟器上启用 **Touch ID / Face ID 硬件解锁**、**CloudKit 密文同步** 与 **系统级 AutoFill 自动填充**。

---

## 1. 环境前置依赖

```bash
# 1. Xcode 16+ (macOS 14+ / iOS 17+ SDK)
xcode-select --install

# 2. Rust 工具链与 Apple 交叉编译目标
rustup target add \
  aarch64-apple-darwin \
  x86_64-apple-darwin \
  aarch64-apple-ios \
  aarch64-apple-ios-sim \
  x86_64-apple-ios

# 3. XcodeGen (由 apple/project.yml 自动生成 Xcode 工程)
brew install xcodegen
```

---

## 2. 一键构建 XCFramework 与生成 Xcode 工程

在 `onevault/` 目录下执行：

```bash
# 1. 编译 macOS + iOS + iOS Simulator 静态库并打包 OneVaultFFI.xcframework
#    同时刷新 apple/Generated/vault_ffi.swift
./scripts/build-xcframework.sh

# 2. 使用 XcodeGen 生成 OneVault.xcodeproj
cd apple
xcodegen generate
open OneVault.xcodeproj
```

---

## 3. Apple Developer Signing & Entitlements 配置

在 Xcode 中打开 `OneVault.xcodeproj` 后，需为 **`OneVault`**（主 App）和 **`OneVaultAutoFill`**（AutoFill 扩展）两个 Target 配置相同的 Developer Team 与以下能力（已在 `apple/project.yml` 中声明）：

| Capability | Identifier（请按个人 Team 替换前缀） | 用途 |
| :--- | :--- | :--- |
| **App Groups** | `group.com.onevault.shared` | 主 App 与 `OneVaultAutoFill` 扩展共享 `onevault.sqlite` (WAL 模式) |
| **Keychain Sharing** | `$(AppIdentifierPrefix)com.onevault.shared` | 共享 `SecretKey` 与受 `.biometryCurrentSet` 保护的 32 字节生物识别包装密钥 |
| **iCloud (CloudKit)** | `iCloud.com.onevault.sync` | 通过 `CKSyncEngine` 仅在 Private Database 同步端到端加密的密文记录 |
| **AutoFill Credential Provider** | 勾选启用 | 注册为 macOS / iOS 系统级密码自动填充提供方 |

> 修改 Identifier 后，请同步更新 `apple/Shared/Security/BiometricKeychainService.swift` 中的 `OneVaultConstants`。

---

## 4. 在 macOS 与 iOS 上启用系统自动填充

* **macOS (Sonoma 14+ / Sequoia 15+)**：
  1. 运行 `OneVault` Scheme 并完成账户初始化（开启 Touch ID）。
  2. 打开 **系统设置 → 通用 → 自动填充与密码**（或 **密码 → 密码选项**），开启 **OneVault AutoFill**。
  3. 在 Safari 或原生 App 的登录框点击钥匙图标，即可通过 Touch ID 毫秒级填充密码并自动将 TOTP 复制到防窥探剪贴板。

* **iOS (iOS 17+ / 18+)**：
  1. 部署至真机或模拟器并开启 Face ID 解锁。
  2. 打开 **设置 → 通用 → 自动填充与密码**（iOS 17 在 **设置 → 密码 → 密码选项**），勾选 **OneVault AutoFill**。
  3. 当系统键盘上方弹出已匹配的账号建议时，轻点即通过 Face ID 解锁（峰值内存 `< 12 MB`，完全规避 iOS 扩展 48 MB 内存红线）。
