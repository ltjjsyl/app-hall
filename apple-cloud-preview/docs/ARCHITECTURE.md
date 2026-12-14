# 系统架构与核心技术实现方案

本文档详细阐述 `apple-cloud-preview` 平台在「**极速免签构建**」「**双端沙箱隔离**」「**GPU 零拷贝低延迟推流**」「**手机端优雅操控 macOS/iOS 应用**」「**Ubuntu `simbox` 混合后端**」与「**全云端反馈改码热更新闭环**」六个维度上的工程架构与代码映射。

---

## 1. 整体分层架构

平台划分为**接入展现层**、**云端控制与 AI 闭环层（Linux）**、**混合算力执行层（Apple Silicon Mac + Ubuntu `simbox`）**三层：

```mermaid
flowchart TB
    subgraph Client["接入与移动端展现层"]
        Git["Git Webhook / CLI / AI 生成器"]
        Mobile["手机端 H5 / PWA 预览器 (web/m.html)"]
        PCWeb["Web 构建与闭环控制台 (web/index.html)"]
    end

    subgraph LinuxCloud["云端控制面、AI 闭环与媒体边缘层 - Linux"]
        API["Control Plane (control-plane/)"]
        Coder["Cloud AI Coder & 自愈引擎 (coder-agent/)"]
        Store["制品与构建日志库 (MinIO / S3)"]
        SFU["WebRTC 媒体网关 (LiveKit SFU + COTURN)"]
    end

    subgraph ComputePool["混合算力执行层 - 支持同一控制面混合组网"]
        subgraph MacCluster["Apple Silicon 节点 (--mode=darwin)"]
            MacAgent["Mac Worker Agent (mac-worker/)"]
            Builder["APFS CoW + 零签 xcodebuild 工作区"]
            iOSPool["iOS Simulator 预热池 (simctl + idb)"]
            MacVMPool["macOS VM 隔离沙箱池 (Tart <= 2/Host)"]
            Streamer["原生流化器 (mac-streamer/: ScreenCaptureKit + VideoToolbox)"]
        end

        subgraph UbuntuCluster["Ubuntu x86_64 节点 (--mode=simbox)"]
            SimboxAgent["Simbox Worker Agent (mac-worker/)"]
            XTool["xtool + 3.1GiB 精简 SDK 零 VM 编译"]
            X86Sim["x86sim 零 VM iOS + turbo thaw/freeze/serve"]
            ReimsKVM["reims-vgpu 316ms 秒醒 macOS KVM"]
        end
    end

    Git --> API
    PCWeb --> API
    Mobile <-->|"扫码预览 / 提意见 / 回滚 / PR"| API
    API <-->|"反馈上下文 & 编译自愈"| Coder
    API <-->|"构建 / 预览 / 原位热更新"| MacAgent
    API <-->|"构建 / 预览 / 原位热更新"| SimboxAgent
    MacAgent --> Builder --> Store
    Store --> iOSPool --> Streamer
    Store --> MacVMPool --> Streamer
    SimboxAgent --> XTool
    SimboxAgent --> X86Sim
    SimboxAgent --> ReimsKVM
    Streamer <--> SFU
    X86Sim <--> SFU
    Mobile <--> SFU
```

---

## 2. 六大核心技术难点的工程落地

### 2.1 构建与运行解耦（Build-Run Decoupling）

昂贵的 Mac mini 算力最常见的浪费来源是「CI 编译完就拉起模拟器干等研发点开」。本平台通过 `ControlStore`（见 `control-plane/store.go`）在状态机层面强制解耦：

1. **构建期**：Worker 领取任务 -> `APFS cp -c -R`（Mac）或 `xtool` 增量目录（Ubuntu）-> 执行增量编译 -> 上报 `BuildReady`。
2. **立即释放**：控制面收到 `BuildReady` 后立刻将 `ActiveBuildSlots--` 并标记 `BuildSlotActive = false`，此时**不占用任何 iOS Simulator 或 macOS VM 运行槽位**。
3. **按需懒加载**：仅当用户使用手机扫描二维码或打开 `/m.html?build=<id>` 时，才触发 `POST /api/v1/sessions` 从预热池分配实例并在 2 秒内推流。

### 2.2 极速免签构建（Zero-Signing + APFS CoW + Compilation Cache）

在 `mac-worker/darwin_toolchain.go` 中封装了针对 Apple Silicon 的标准命令生成器：

- **APFS 写时复制克隆**：`cp -c -R /Volumes/FastNVMe/WarmCache/<Scheme> /Volumes/FastNVMe/Jobs/<BuildID>`，在 0.1 秒内以零额外磁盘空间获得数 GB 热缓存工作区。
- **iOS 原生 arm64 模拟器免签编译**：
  ```bash
  xcodebuild -scheme <Scheme> -configuration Debug -derivedDataPath <Dir> \
    -sdk iphonesimulator -destination 'generic/platform=iOS Simulator' \
    ARCHS=arm64 ONLY_ACTIVE_ARCH=YES CODE_SIGNING_ALLOWED=NO \
    COMPILER_INDEX_STORE_ENABLE=NO STATELESS_COMPILATION_CACHE_ENABLE=YES build
  ```
- **macOS 原生 arm64 本地 Ad-Hoc 免签编译**：
  ```bash
  xcodebuild -scheme <Scheme> -configuration Debug -derivedDataPath <Dir> \
    -destination 'platform=macOS,arch=arm64' \
    ARCHS=arm64 ONLY_ACTIVE_ARCH=YES CODE_SIGN_IDENTITY=- \
    CODE_SIGNING_REQUIRED=NO ENABLE_HARDENED_RUNTIME=NO build
  ```

### 2.3 双端隔离边界与 Apple SLA 合规

| 对比项 | iOS App (`ios_simulator`) | macOS App (`macos_vm`) |
| :--- | :--- | :--- |
| 为什么区分 | iOS 模拟器拥有独立 UIKit 视口，单机多开互不抢占全局鼠标 | 单个 macOS WindowServer 全局仅有一个活跃鼠标指针与键焦，直接桌面多开会导致指针串扰与宿主机逃逸 |
| 隔离方案（Mac 宿主机） | `xcrun simctl clone` 进程级隔离 + `idb` HID 注入 | **Cirrus Labs Tart**（Apple `Virtualization.framework`）完整客户机 VM 隔离 |
| 隔离方案（Ubuntu `simbox`） | `x86sim` 零 VM 进程隔离 + `cgroup v2` 冻醒 | `reims-vgpu` + QEMU/KVM 独立客户机 VM + QMP 内存休眠 |
| 单机配额硬限制 | 依据物理内存弹性配置（64GB M4 Pro 建议 6~10 路） | **强制上限 `<= 2` 路**（`protocol.AppleSLAMaxMacOSVMsPerHost = 2`，严格遵守 Apple macOS 许可协议） |
| 回收策略 | `simctl delete` 或 `simbox turbo freeze`（0% CPU） | `tart stop && delete` 或 `simbox vm standby`（0% CPU） |

### 2.4 GPU 零拷贝采集与硬件零 B 帧编码

位于 `mac-streamer/Sources/MacStreamer/`（已通过 GitHub Actions `macos-15` Release 编译验证）：

- **`CaptureEngine.swift`**：使用 macOS 13+ `ScreenCaptureKit`。对于 iOS 模拟器，通过 `SCContentFilter(desktopIndependentWindow:)` 绑定指定窗口，即使同一台 Mac 上多个模拟器窗口重叠，也不会互相遮挡画面；同时启用 `capturesAudio = true` 隔离捕获单进程音频。
- **`H264HardwareEncoder.swift`**：使用 `VideoToolbox` 硬件加速编码，强制开启 `RealTime = true`、关闭 B 帧（`AllowFrameReordering = false`）、采用 `H264_Baseline_AutoLevel` 与 1 秒 IDR 关键帧间隔，将编码延迟压低至 5ms 内，同时兼容 iOS Safari 与全系 Android 手机硬解。
- **`HIDInjector.swift` & `MacStreamerCLI.swift`**：通过 `CGEvent` 注入相对光标、右键、平滑滚轮、修饰键快捷键与 Unicode 原生输入法文本，并经 `AXUIElement` 上报活跃窗口边界。
- **WebRTC SFU 转发与 NAT 穿透**：`control-plane/livekit_jwt.go` 为每次预览会话动态签发绑定房间与 `CanPublishData=true` 的 HS256 JWT，配合 `deploy/livekit.yaml` 与 `deploy/turnserver.conf`（已封禁私网段防 SSRF 转发滥用）实现 4G/5G 手机公网直连与多人同屏围观。

### 2.5 手机端操控 macOS / iOS 应用的交互设计

在 `web/js/mobile-viewer.js` 与 `web/js/renderer.js` 中实现了双端差异化操控层：

1. **iOS 直触模式**：1:1 归一化触控坐标，底部悬浮辅助栏提供「提意见」「Home」「旋转」「摇一摇（调出 Debug 菜单）」「原生键盘同步」「实时 `os_log` 抽屉」。
2. **macOS 虚拟触控板模式（默认）**：单指滑动控制高清虚拟光标相对位移（支持 macOS `.onHover` / `NSTrackingArea` 悬停态），单指轻点左键，双指轻点或快捷按钮唤起原生 `NSMenu` 右键菜单，双指滑动映射为像素级平滑滚轮。
3. **智能窗口聚焦（Window Auto-Fit）**：Mac 端通过 `AXUIElement` 上报活跃 `NSWindow` 归一化矩形，手机端一键放大裁剪聚焦到当前 App 窗口。
4. **原生输入法同步（IME Sync）**：点击「键盘」呼出手机自身软键盘输入中文/账号密码，一次性经 `CGEvent.keyboardSetUnicodeString`、`idb ui text` 或 `simbox native type` 注入。

### 2.6 Ubuntu `x86_64` 零 Mac 混合后端（`--mode=simbox`）

位于 `mac-worker/simbox_toolchain.go` 与 `deploy/linux-bootstrap/setup-ubuntu-simbox.sh`，通过严格的子进程边界调用 [`anshpay/simbox`](https://github.com/anshpay/simbox)（隔离底层 GPLv3 `x86sim`）：

| 阶段 | Apple Silicon Mac 节点（`--mode=darwin`） | Ubuntu `x86_64` 节点（`--mode=simbox`） |
| :--- | :--- | :--- |
| **iOS 编译** | APFS `cp -c` + `xcodebuild -sdk iphonesimulator` | `simbox dev build`（Linux Swift + `xtool` 3.1 GiB 精简 SDK） |
| **iOS 运行与休眠** | `xcrun simctl clone/boot` + `delete` | `simbox turbo thaw`（<300ms 零 CPU 唤醒，冷启动自动降级 `native create/boot`）+ 结束时 `turbo freeze` |
| **iOS 画面与触控** | `ScreenCaptureKit` + `VideoToolbox` + `idb` | `simbox turbo serve`（H.264）+ `simbox native tap / type / pointer / rotate` |
| **macOS 编译与运行** | Ad-Hoc `xcodebuild` + `tart` VM（SLA≤2） | `simbox vm wake --wait-ssh --pin`（~316ms QMP 唤醒 `reims-vgpu` KVM）+ 完成后立即 `vm standby` 释放 CPU |
| **适用场景** | 复杂存量 `.xcodeproj`、对外商用 SaaS 与 Apple SLA 合规生产 | 个人开发、内部测试与 AI 生成 SwiftUI App 的低成本 Ubuntu 单机闭环 |

### 2.7 全云端闭环：手机提意见 → AI 自愈改码 → 原位热更新 → 回滚 / PR

位于 `coder-agent/coder.go`、`control-plane/closed_loop.go` 与 `mac-worker/agent.go`（`applyHotReload`）：

```mermaid
sequenceDiagram
    participant Phone as 手机预览器 (v1)
    participant CP as Control Plane (closed_loop.go)
    participant AI as Cloud AI Coder (coder-agent)
    participant Worker as Mac / Ubuntu Worker

    Phone->>CP: POST /api/v1/feedback (意见 + 命中控件 + os_log)
    CP-->>Phone: WS session_event: feedback_coding (第 1 轮)
    CP->>AI: GeneratePatch(反馈上下文 + 当前 SwiftUI 源码)
    AI-->>CP: PatchOutput (新源码 + Unified Diff + CommitSHA)
    CP->>Worker: 派发增量 BuildJob (v2)
    alt 编译报错（自愈循环，最多 3 轮）
        Worker-->>CP: BuildFailed (swiftc stderr)
        CP->>AI: GeneratePatch(..., CompilerStderr)
        AI-->>CP: 自动修正补丁
        CP->>Worker: 重编并验证通过 (BuildReady)
    end
    CP->>Worker: Poll 下发 HotReloadTask (不销毁沙箱)
    Worker->>Phone: 原位覆盖安装并通过同一 WS 推送 v2 FrameState
    CP-->>Phone: WS session_event: hot_reloaded:v2:<sha>
    opt 验收或回退
        Phone->>CP: POST /api/v1/sessions/{id}/rollback (revision=1)
        Phone->>CP: POST /api/v1/feedback/{id}/pr (生成 GitHub PR 草案)
    end
```

核心设计要点：
- **双模改码后端**：配置 `APPHALL_LLM_BASE_URL` + `APPHALL_LLM_API_KEY` 自动走 OpenAI-Compatible `/v1/chat/completions` 接口；未配置 Key 时自动启用内置确定性 SwiftUI Patcher，保证离线、开发与 CI 环境零依赖闭环运行。
- **零断线原位热更新**：Worker 维护活跃沙箱句柄表（`activeSandboxHandle`），收到 `HotReloadTask` 后直接在运行中的模拟器/VM 上覆盖安装（`simctl install + launch` 或 `simbox dev run --no-build`）并经原 WebSocket 推送新帧，手机端无需重新扫码。
- **不可变版本链与安全出口**：每轮反馈自动归档至 `revisions[rootBuildID]`（`v1 → v2 → v3`），随时一键回滚；验收满意后生成 `preview/<root-build-id>` PR 草案，禁止 AI 直推 `main`。
