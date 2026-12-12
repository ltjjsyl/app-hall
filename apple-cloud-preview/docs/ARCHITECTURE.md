# 系统架构与核心技术实现方案

本文档详细阐述 `apple-cloud-preview` 平台在「**极速免签构建**」「**双端沙箱隔离**」「**GPU 零拷贝低延迟推流**」与「**手机端优雅操控 macOS/iOS 应用**」四个维度上的工程架构与代码映射。

---

## 1. 整体分层架构

平台划分为**接入展现层**、**云端控制与媒体边缘层（Linux）**、**Apple Silicon 算力执行层（macOS）**三层：

```mermaid
flowchart TB
    subgraph Client["接入与移动端展现层"]
        Git["Git Webhook / CLI / AI 生成器"]
        Mobile["手机端 H5 / PWA 预览器 (web/m.html)"]
        PCWeb["Web 构建与集群验证台 (web/index.html)"]
    end

    subgraph LinuxCloud["云端控制面与媒体边缘层 - Linux"]
        API["Control Plane (control-plane/)"]
        Store["制品与构建日志库 (MinIO / S3)"]
        SFU["WebRTC 媒体网关 (LiveKit SFU + COTURN)"]
    end

    subgraph MacCluster["Apple Silicon 算力执行层 - M2/M4 Mac 集群"]
        Agent["Mac Worker Agent (mac-worker/)"]
        Builder["APFS CoW + 零签 xcodebuild 工作区"]
        iOSPool["iOS Simulator 预热池 (simctl + idb)"]
        MacVMPool["macOS VM 隔离沙箱池 (Tart <= 2/Host)"]
        Streamer["原生流化器 (mac-streamer/: ScreenCaptureKit + VideoToolbox)"]
    end

    Git --> API
    PCWeb --> API
    API <--> Agent
    Agent --> Builder
    Builder --> Store
    Store --> iOSPool
    Store --> MacVMPool
    iOSPool --> Streamer
    MacVMPool --> Streamer
    Streamer <--> SFU
    Mobile <--> API
    Mobile <--> SFU
```

---

## 2. 五大核心技术难点的工程落地

### 2.1 构建与运行解耦（Build-Run Decoupling）

昂贵的 Mac mini 算力最常见的浪费来源是「CI 编译完就拉起模拟器干等研发点开」。本平台通过 `ControlStore`（见 `control-plane/store.go`）在状态机层面强制解耦：

1. **构建期**：`mac-worker` 领取任务 -> `APFS cp -c -R` 克隆预热 `DerivedData` -> 执行增量 `xcodebuild` -> 上传 `.app.zip` 至对象存储 -> 上报 `BuildReady`。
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
| 隔离方案 | `xcrun simctl clone` 进程级隔离 + `idb` HID 注入 | **Cirrus Labs Tart**（Apple `Virtualization.framework`）完整客户机 VM 隔离 |
| 单机配额硬限制 | 依据物理内存弹性配置（64GB M4 Pro 建议 6~10 路） | **强制上限 `<= 2` 路**（`protocol.AppleSLAMaxMacOSVMsPerHost = 2`，严格遵守 Apple macOS 许可协议） |
| 用完即焚 | `xcrun simctl delete <udid>` | `tart stop <vm> && tart delete <vm>` |

### 2.4 GPU 零拷贝采集与硬件零 B 帧编码

位于 `mac-streamer/Sources/MacStreamer/`：

- **`CaptureEngine.swift`**：使用 macOS 13+ `ScreenCaptureKit`。对于 iOS 模拟器，通过 `SCContentFilter(desktopIndependentWindow:)` 绑定指定窗口，即使同一台 Mac 上多个模拟器窗口重叠，也不会互相遮挡画面；同时启用 `capturesAudio = true` 隔离捕获单进程音频。
- **`H264HardwareEncoder.swift`**：使用 `VideoToolbox` 硬件加速编码，强制开启 `RealTime = true`、关闭 B 帧（`AllowFrameReordering = false`）、采用 `H264_Baseline_AutoLevel` 与 1 秒 IDR 关键帧间隔，将编码延迟压低至 5ms 内，同时兼容 iOS Safari 与全系 Android 手机硬解。
- **WebRTC SFU 转发与 NAT 穿透**：`control-plane/livekit_jwt.go` 为每次预览会话动态签发绑定房间与 `CanPublishData=true` 的 HS256 JWT，配合 `deploy/livekit.yaml` 与 `deploy/turnserver.conf`（已封禁私网段防 SSRF 转发滥用）实现 4G/5G 手机公网直连与多人同屏围观。

### 2.5 手机端操控 macOS 桌面应用的交互设计

在 `web/js/mobile-viewer.js` 与 `mac-streamer/Sources/MacStreamer/HIDInjector.swift` 中实现了双端差异化操控层：

1. **iOS 直触模式**：1:1 归一化触控坐标，底部悬浮辅助栏提供「Home」「旋转」「摇一摇（调出 Debug 菜单）」「原生键盘同步」「实时 `os_log` 抽屉」。
2. **macOS 虚拟触控板模式（默认）**：单指滑动控制高清虚拟光标相对位移（支持 macOS `.onHover` / `NSTrackingArea` 悬停态），单指轻点左键，双指轻点或快捷按钮唤起原生 `NSMenu` 右键菜单，双指滑动映射为像素级平滑滚轮。
3. **智能窗口聚焦（Window Auto-Fit）**：Mac 端通过 `AXUIElement` 上报活跃 `NSWindow` 归一化矩形，手机端一键放大裁剪聚焦到当前 App 窗口，避免小屏上看 4K 桌面字体过小。
4. **原生输入法同步（IME Sync）**：点击「键盘输入」呼出手机自身软键盘输入中文/账号密码，一次性经 `CGEvent.keyboardSetUnicodeString` 或 `idb ui text` 注入。

### 2.6 Ubuntu `x86_64` 零 Mac 混合后端（`--mode=simbox`）

位于 `mac-worker/simbox_toolchain.go` 与 `deploy/linux-bootstrap/setup-ubuntu-simbox.sh`，通过严格的子进程边界调用 [`anshpay/simbox`](https://github.com/anshpay/simbox)（隔离底层 GPLv3 `x86sim`）：

| 阶段 | Apple Silicon Mac 节点（`--mode=darwin`） | Ubuntu `x86_64` 节点（`--mode=simbox`） |
| :--- | :--- | :--- |
| **iOS 编译** | APFS `cp -c` + `xcodebuild -sdk iphonesimulator` | `simbox dev build`（Linux Swift + `xtool` 3.1 GiB 精简 SDK） |
| **iOS 运行与休眠** | `xcrun simctl clone/boot` + `delete` | `simbox turbo thaw`（<300ms 零 CPU 唤醒，冷启动自动降级 `native create/boot`）+ 结束时 `turbo freeze` |
| **iOS 画面与触控** | `ScreenCaptureKit` + `VideoToolbox` + `idb` | `simbox turbo serve`（H.264）+ `simbox native tap / type / pointer / rotate` |
| **macOS 编译与运行** | Ad-Hoc `xcodebuild` + `tart` VM（SLA≤2） | `simbox vm wake --wait-ssh --pin`（~316ms QMP 唤醒 `reims-vgpu` KVM）+ 完成后立即 `vm standby` 释放 CPU |
| **适用场景** | 复杂存量 `.xcodeproj`、对外商用 SaaS 与 Apple SLA 合规生产 | 个人开发、内部测试与 AI 生成 SwiftUI App 的低成本 Ubuntu 单机闭环 |

