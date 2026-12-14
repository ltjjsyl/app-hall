# 自动化测试与端到端验证报告

本文档记录 `apple-cloud-preview` 的全栈测试矩阵与实际验证结果，覆盖 Go 单元测试（含并发竞态检测）、Apple Silicon 原生交叉编译、7 阶段自动化 API/调度 E2E 验证，以及浏览器真实桌面/手机视口全链路交互验证。

---

## 1. Go 单元与集成测试（`go test -count=1 -race ./...`）

| 测试包 | 用例名称 | 验证目标 | 结果 |
| :--- | :--- | :--- | :--- |
| `control-plane` | `TestLiveKitJWTSignAndVerify` | RFC 7519 HS256 JWT 签发、VideoGrant（`CanPublishData=true`）、错误密钥拒绝与过期拒绝 | PASS |
| `control-plane` | `TestBuildRunDecouplingLifecycle` | 构建期间占用编译槽位，构建完成 `BuildReady` 后立即归零且运行态槽位保持为 0 | PASS |
| `control-plane` | `TestAppleSLAMaxTwoMacOSVMsEnforcement` | 单机上报 >2 个 VM 配额强制钳制为 2；第 3 路 macOS VM 返回 `ErrNoCapacity`；同机 iOS 模拟器并发不受阻塞；释放后自动下发 `StopSandboxes` | PASS |
| `control-plane` | `TestWebSocketRelayAndIdleReaper` | RFC 6455 WS 双向帧/HID 转发及空闲超时自动回收器（Idle Reaper） | PASS |
| `mac-worker` | `TestDarwinToolchainCommandBuilders` | APFS `cp -c -R`、iOS 免签 `xcodebuild`、macOS Ad-Hoc `xcodebuild`、Tart 虚拟显示器设置及 `idb ui tap` 坐标映射 | PASS |
| `mac-worker` | `TestSimulatedSandboxIOSAndMacOSInteractions` | iOS 点击/原生 IME 注入/Home 键切换 SpringBoard；macOS 虚拟触控板 `onHover` 命中、右键 `NSMenu` 与 `⌘N` 快捷键 | PASS |
| `mac-worker` | `TestEndToEndAgentAndControlPlaneLoop` | 真实 HTTP + WS 闭环：提交新 macOS 构建 -> Worker 自动编译就绪 -> 手机端建立预览会话 -> 实时收到首帧 `FrameState` | PASS |
| `coder-agent` | `TestDeterministicSwiftUIPatcherAndUnifiedDiff` | 中文/英文反馈解析（翡翠绿、24pt 圆角、深色模式、按钮改文案）、SwiftUI 源码更新与标准 Unified Diff 生成 | PASS |
| `coder-agent` | `TestOpenAICompatibleLLMClient` | 真实 HTTP 调测 OpenAI-Compatible `/v1/chat/completions` 接口与编译 `stderr` 自愈回传 | PASS |
| `mac-worker` | `TestClosedLoopSelfHealingHotReloadAndRollback` | 完整云端闭环：手机 WS 保持不断线 -> 提交反馈（注入首轮编译报错）-> AI 2 轮自愈编译通过 -> 原位热更新 `v2`（`#10b981`）-> PR 草案 -> 原位回滚 `v1` | PASS |
| `mac-worker` | `TestSimboxToolchainCommandBuilders` | Ubuntu `simbox dev build` / `native create/boot/tap/type/rotate` / `turbo thaw/freeze/serve` / `vm wake/standby` 命令构造及防注入校验 | PASS |
| `mac-worker` | `TestSimboxModeEndToEndWithMockRunner` | `--mode=simbox` 全链路闭环：iOS 零 VM 编译 -> 手机连接触发 thaw/fallback + `turbo serve` -> HID 触控透传 -> 结束触发 `turbo freeze`；macOS 路由 KVM `vm wake` -> `vm standby` | PASS |

---

## 2. Apple Silicon 原生交叉编译验证

在 Linux 环境中执行：
```bash
GOOS=darwin GOARCH=arm64 go build ./mac-worker/cmd/mac-worker
GOOS=darwin GOARCH=arm64 go build ./control-plane/cmd/control-plane
```
- 验证产出标准 `Mach-O 64-bit arm64 executable`（Apple Silicon 原生可执行文件），无外部 cgo 或第三方模块依赖。

---

## 3. 8 阶段全自动 E2E 脚本验证（`./scripts/verify-e2e.sh`）

1. **阶段 1**：`go vet ./...` 与 `go test -count=1 -v -race ./...` 全部 12 个核心测试通过，0 竞态告警。
2. **阶段 2**：`darwin/arm64` 与 `linux/amd64` 双平台二进制编译通过。
3. **阶段 3**：真实启动 `control-plane` 与 `mac-worker` 守护进程，集群健康检查报告 `healthy_mac_workers=1`、`ios_slots_free=8/8`、`macos_vm_slots_free=2/2`。
4. **阶段 4**：通过 `POST /api/v1/builds` 发起 `VerifySwiftUI iOS` 极速构建，自动完成 `cloning_cow -> compiling -> uploading_artifact -> ready`，并断言 `build_slot_active == false` 且 `active_sessions == 0`。
5. **阶段 5**：连续分配 2 个 `bld-mac-deskflow` 的 macOS VM 会话均成功，第 3 个并发请求被控制面准确拦截并返回 **HTTP 429**（Apple SLA <= 2 强校验）；同时并发分配 iOS Simulator 会话成功且签发合法 3 段式 LiveKit JWT。
6. **阶段 6（云端反馈闭环）**：调用 `POST /api/v1/feedback`（开启 `simulate_compile_error: true`）触发 2 轮 AI 编译自愈校验 -> 原位热更新 `v2`（`#10b981`）-> `POST /api/v1/feedback/{id}/pr` 生成 `preview/*` PR 草案 -> `POST /api/v1/sessions/{id}/rollback` 原位回滚至 `v1`。
7. **阶段 7**：调用 `DELETE /api/v1/sessions/{id}` 结束全部 3 个会话，断言所有配额 100% 回收至 `ios_slots_free=8/8`、`macos_vm_slots_free=2/2`。
8. **阶段 8**：校验 `/`（含 `feedback-container`）、`/m.html`（含 `btn-ios-feedback`）、`/js/qrcode-svg.js`、`/manifest.webmanifest` 静态资产全部正常响应。

---

## 4. GitHub Actions 云端自动化验证体系（`.github/workflows/apple-cloud-preview-ci.yml`）

推送至 GitHub 或发起 PR 时自动并行执行 3 路验证作业（也支持在 GitHub Actions 页面手动 `workflow_dispatch` 触发）：

1. **`go-race-and-closed-loop-e2e` (`ubuntu-latest`)**：Shell 脚本语法检查 + 完整 8 阶段 `./scripts/verify-e2e.sh`。
2. **`swift-macos-streamer-build` (`macos-15`)**：在 GitHub 托管的 Apple Silicon macOS 15 环境中执行 `swift build -c release` 真实编译验证 `ScreenCaptureKit` + `VideoToolbox` + `CGEvent` / `AXUIElement` 原生流化器，并执行 `--help` / `--version` 烟雾校验。
3. **`web-closed-loop-browser-verify` (`ubuntu-latest`)**：启动真实 `control-plane` + `mac-worker`，运行 [scripts/verify-browser.mjs](../scripts/verify-browser.mjs) 在无头 Chromium 桌面端（`1366×900`）与手机端（`390×844`）自动走通「打开预览 `v1` → 点击提意见开启编译报错自愈 → 自动原位热更新 `v2` → 查看 Unified Diff 与 PR 草案 → 回滚 `v1` → 桌面台核验闭环审计记录」，断言 0 控制台/页面报错。

---

## 4. 浏览器可视化与手机端视口交互验证

在真实无头浏览器中分别以桌面视口（`1366×900`）与手机视口（`390×844`）执行完整用户流程，**控制台 0 报错（0 Console / Page Errors）**：

1. **PC 构建与集群验证台（`http://localhost:8090/`，`1366×900`）**：
   - 顶栏准确展示节点在线状态、iOS 8/8、macOS VM 2/2 与 0 活跃会话；右侧停靠区清晰渲染可扫 ISO SVG 二维码。
   - 点击「立即云端极速构建」触发 `PulsePay iOS` 构建，自动完成并展示「制品就绪 · 免签包」与「✓ 构建算力已释放 · 按需扫码零空转」。
2. **手机端 iOS Simulator 预览器（`/m.html?build=bld-ios-finpulse`，`390×844`）**：
   - iOS 18.2 实时画面流畅渲染，无遮挡。
   - 点击「键盘输入」输入中文文本「手机真机云测通过」，成功同步至应用内 `SwiftUI TextField`；展开「日志」抽屉可实时看到 `[Sandbox.Boot]`、`[ScreenCaptureKit]` 与 `[IME.TextInput]` 日志。
   - 点击「Home」成功切至 iOS SpringBoard 主屏并可切回应用；点击「结束」成功销毁会话并释放槽位。
3. **手机端 macOS Sequoia Tart VM 预览器（`/m.html?build=bld-mac-deskflow`，`390×844`）**：
   - 自动切换为 macOS 专属操控界面（触控板光标 / 直触点按、右键菜单、窗口聚焦、底部 `⌘/⌥/⌃/Esc/Tab/⌘N/⌘W` 快捷栏）。
   - 点击「⌘N 新建」成功在 macOS 应用内新增并聚焦第 3 个文档标签 `Canvas-3.flow`；点击「右键菜单」成功在画布中弹出原生 `AppKit.NSMenu` 右键菜单；点击「结束」干净回收 VM 槽位。
4. **视觉细节优化**：针对浏览器巡检发现的按钮两行折行细节，已补充 `white-space: nowrap` 与紧凑内边距，确保 390px 窄屏与桌面停靠栏均为单行利落排版。

---

## 5. 一键复现命令

```bash
cd apple-cloud-preview
./scripts/verify-e2e.sh
```
