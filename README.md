# app-hall

独立应用工程合集。

## 项目列表

* [`onevault/`](./onevault/) — 对标 1Password 核心安全白皮书自研的零知识密码管理器（Rust Core + UniFFI + macOS 14+ / iOS 17+ 原生 SwiftUI 与 AutoFill 扩展）。详情见 [onevault/README.md](./onevault/README.md)。
* [`apple-cloud-preview/`](./apple-cloud-preview/) — **AppHall Cloud Preview**：iOS / macOS App 全云端极速免签构建、手机端实时交互预览（iOS 直触 + macOS 虚拟触控板）、**手机提意见 → 云端 AI 改码自愈 → 原位热更新 → 回滚/PR 草案**完整闭环，支持 Apple Silicon Mac (`--mode=darwin`) 与 Ubuntu `x86_64` (`--mode=simbox`) 混合组网及 GitHub Actions 三路 CI 验证。详情见 [apple-cloud-preview/README.md](./apple-cloud-preview/README.md)。
* [`cloud-window/`](./cloud-window/) — **CloudWindow（云窗）**：将所有 AI Agent（Claude Code、Codex、Cursor 等）的云浏览器统一收进 iPhone，提供零知识登录态加密同步、Face ID 一次性密钥密码填充、手机视口直接触控接管、动态反向 SOCKS5 手机网络隧道与原生 iOS App。详情见 [cloud-window/README.md](./cloud-window/README.md)。
