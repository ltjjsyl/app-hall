# 分阶段实施计划、最小依赖与硬件容量规划

本文档定义 `apple-cloud-preview` 的演进路线图、宿主机最小安装集以及不同成本/合规场景下的硬件资源选型建议。

---

## 阶段一：全云端闭环 MVP 与自动化验证体系（已完成并全绿通过 GitHub CI）

**目标**：打通「免签极速构建 → 构建与运行解耦 → 手机端交互预览 → 反馈改码自愈 → 原位热更新 → 回滚 / PR 草案」全链路，同时支持物理 Mac 与 Ubuntu `simbox` 双后端，并建立 GitHub Actions 三路云端验证。

| 模块 | 核心交付物 | 当前状态 |
| :--- | :--- | :--- |
| 共享协议层 (`protocol/`) | 构建任务、`WorkerMode`（`simulated`/`darwin`/`simbox`）、Apple SLA≤2 配额、闭环反馈、`HotReloadTask` 与 `PRDraft` 协议 | 已完成 |
| 云端改码引擎 (`coder-agent/`) | OpenAI-Compatible LLM 接入 + 内置确定性 SwiftUI Patcher、Unified Diff 生成、编译 `stderr` 自愈重试与 PR 草案构建 | 已完成并测试通过 |
| 控制面 (`control-plane/`) | REST API、HS256 LiveKit JWT、RFC 6455 WS Relay、空闲自动回收、闭环编排与原位回滚接口 | 已完成并测试通过 |
| 混合算力 Worker (`mac-worker/`) | Apple Silicon `darwin` 命令编排 + Ubuntu `simbox` 子进程编排 + 零断线原位热更新 + 交互仿真沙箱 | 已完成并测试通过 |
| 原生流化器 (`mac-streamer/`) | `ScreenCaptureKit` 零拷贝采集、`VideoToolbox` 零 B 帧编码、`CGEvent` + `AXUIElement` 注入 | 已在 GitHub `macos-15` Release 编译通过 |
| 前端与手机端 (`web/`) | PC 构建/集群/闭环审计台、ISO QR SVG 编码器、手机 H5/PWA（iOS 辅助栏 + macOS 虚拟触控板 + 提意见/Diff/回滚抽屉） | 已通过 Playwright 全链路验证 |
| 部署与验证体系 (`deploy/`, `scripts/`, `.github/`) | Docker Compose、Mac/Ubuntu 双平台初始化脚本、8 阶段 E2E 脚本、Playwright 浏览器脚本与 GitHub Actions 3 作业 CI | 已上线并全绿通过 |

---

## 阶段二：真实物理节点接入与低延迟 WebRTC 视频轨联调（建议周期：2~3 周）

**目标**：接入真实 Apple Silicon Mac mini（或 Ubuntu GPU 服务器），接通真实音视频 RTP 轨道推流，将常规增量构建稳定压缩至 2~15 秒。

1. **物理节点初始化**：
   - **Apple Silicon Mac mini**：执行 `deploy/mac-bootstrap/setup-mac-node.sh` 与 `build-tart-golden-image.sh`，以 `--mode=darwin` 注册至云端控制面（无需公网 IP）。
   - **Ubuntu `x86_64` 低成本节点（个人/内部测试）**：执行 `XCODE_XIP=/path/to/Xcode.xip FETCH_RUNTIME=1 ./deploy/linux-bootstrap/setup-ubuntu-simbox.sh`，以 `--mode=simbox` 注册至控制面。
2. **WebRTC 原生媒体轨道桥接**：
   - 将 `mac-streamer` 的 `H264HardwareEncoder` Annex-B NAL 输出接入 LiveKit Swift SDK / `pion/webrtc` RTP 视频轨；DataChannel 继续沿用 `protocol.HIDEvent` JSON 协议，前端零改造平滑切换。
3. **真实 Git 迭代工作区与热缓存刷新**：
   - 为核心仓库主干分支配置每小时后台增量预编译任务，维护 APFS CoW 热缓存（Mac）或 SwiftPM `.build` 缓存（Ubuntu），保障 90%+ 增量命中率。
4. **制品对象存储流转**：
   - 构建完成后经 MinIO S3 Presigned URL 上传 `.app.zip`，运行节点按需内网秒级拉取安装。

---

## 阶段三：多机集群持久化调度与团队研发协同（建议周期：3~4 周）

**目标**：面向多研发团队高并发与生产合规要求，完善持久化状态存储、自动 PR 与远程排障。

1. **持久化控制面与多节点亲和调度**：
   - `ControlStore` 底层由内存升级为 PostgreSQL + Redis（接口保持不变），支持按节点类型（`darwin` vs `simbox`）、Xcode 版本与合规标签路由。
2. **云端录屏与崩溃堆栈自动回传**：
   - 接入 LiveKit Egress 自动录制验收操作视频（MP4）；自动解析 `~/Library/Logs/DiagnosticReports/*.ips` 崩溃日志实时推送至手机日志抽屉。
3. **GitHub PR 自动化闭环**：
   - 监听 PR Webhook 自动构建并在 PR 评论附带「手机扫码即测」二维码卡片；手机端验收点击「生成 PR」直接调用 `gh` / GitHub API 创建真实 Pull Request。

---

## Mac 宿主机最小安装集参考（避免装满 60GB 全家桶）

| 运行角色 | 是否需要完整 `Xcode.app` | 最小必装清单 | 约占磁盘 |
| :--- | :---: | :--- | :---: |
| **Mac 宿主机（编译 + iOS + macOS VM）** | **需要**（仅装 Command Line Tools 缺少 `xcodebuild` 引擎与 iOS SDK/Simulator） | 单版本 `Xcode.app` + **仅 1 个 iOS Simulator Runtime** + `tart` + `idb` + `mac-worker` + `mac-streamer`（**不装** watchOS/tvOS/visionOS 与 4GB AI 补全模型） | 20 ~ 25 GB |
| **Mac 宿主机（仅 macOS App）** | **需要** | 单版本 `Xcode.app`（0 个 Simulator Runtime）+ `tart` + `mac-worker` | 12 ~ 14 GB |
| **Tart macOS 虚拟机内部** | **完全不需要** | 仅需 2MB 编译好的 `/usr/local/bin/mac-streamer` 二进制（调用系统自带 `ScreenCaptureKit` / `VideoToolbox`） | < 10 MB |

---

## 硬件容量与成本起步建议

| 规模与合规场景 | 推荐硬件拓扑 | 并发与闭环耗时评估 |
| :--- | :--- | :--- |
| **个人 / 内部极低成本方案（零 Mac 硬件）** | **1 台 Ubuntu `x86_64` 云服务器（16C32G + 入门 GPU）**，单机跑 Control Plane + AI Coder + `--mode=simbox` | 4~8 路零 VM iOS 预览（KSM 共享内存），`xtool` 增量编 ~1.5s，单轮闭环 **~15~25 秒**（*注意 Apple SLA 仅限个人/内部非商用*） |
| **中小团队合规生产起步（推荐）** | **1 台 Linux 云主机（8C16G, 50Mbps）** + **1~2 台本地/托管 Mac mini（M4 Pro, 64GB, 2TB SSD）** | 2 路并发构建 + **12~16 路 iOS 预览** 或 **4 路 macOS Tart VM 预览**，单轮闭环 **~20~35 秒** |
| **中大型团队混合弹性扩容** | 本地 Mac mini 承担基线合规流量 + **Ubuntu `simbox`** 承担内部草稿验证 + **AWS EC2 Mac / Scaleway** 承担高峰溢出 | 调度器按合规标签与槽位水位自动路由，兼顾成本与 Apple SLA |
