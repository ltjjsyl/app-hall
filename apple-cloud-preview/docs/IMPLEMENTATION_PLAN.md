# 分阶段实施计划与硬件容量规划

本文档定义 `apple-cloud-preview` 从当前已验证的 MVP 工程向团队级生产平台演进的三阶段路线图与硬件资源选型建议。

---

## 阶段一：MVP 核心闭环（已完成基础工程落地与自动化验证）

**目标**：跑通「免签极速构建 -> 构建与运行解耦 -> 手机端 H5/PWA 实时交互预览」全链路，并在单机/仿真环境实现全自动化验证。

| 模块 | 核心交付物 | 当前状态 |
| :--- | :--- | :--- |
| 共享协议层 (`protocol/`) | 构建任务、Apple SLA 2-VM 配额、LiveKit 会话、HID/FrameState 协议 | 已完成 |
| 控制面 (`control-plane/`) | REST API、HS256 LiveKit JWT、RFC 6455 WS Relay、空闲自动回收器 | 已完成并测试通过 |
| Mac Worker (`mac-worker/`) | APFS CoW / 免签 `xcodebuild` / `simctl` / `Tart` / `idb` 命令编排 + 仿真沙箱引擎 | 已完成并测试通过 |
| 原生流化器 (`mac-streamer/`) | `ScreenCaptureKit` 零拷贝采集、`VideoToolbox` 零 B 帧编码、`CGEvent` + `AXUIElement` 注入 | 已完成源码与 `Package.swift` |
| 前端与手机端 (`web/`) | PC 构建控制台、原生 ISO QR SVG 编码器、手机 H5/PWA（iOS 辅助栏 + macOS 虚拟触控板） | 已完成并可视化验证 |
| 部署脚本 (`deploy/`, `scripts/`) | Docker Compose（LiveKit + COTURN + MinIO）、Mac 节点初始化脚本、7 阶段 E2E 验证脚本 | 已完成 |

---

## 阶段二：真机物理集群接入与极速构建实测（建议周期：2~3 周）

**目标**：将 `mac-worker` 与 `mac-streamer` 部署至真实 Apple Silicon Mac mini，接通 LiveKit WebRTC 视频轨道推流，将常规增量构建稳定压缩至 30 秒内。

1. **物理机初始化与 Tart 黄金镜像制作**：
   - 在 Mac mini (M4 Pro) 执行 `deploy/mac-bootstrap/setup-mac-node.sh` 与 `build-tart-golden-image.sh`。
   - 在 Tart 黄金镜像内一次性授予 `mac-streamer` 屏幕录制（Screen Recording）与辅助功能（Accessibility）TCC 权限。
2. **WebRTC 原生媒体轨道桥接**：
   - 将 `mac-streamer` 的 `H264HardwareEncoder` Annex-B NAL 输出接入 LiveKit Swift SDK / `pion/webrtc` RTP 视频轨，替换开发态 Canvas 状态渲染通道；DataChannel 继续沿用现有 `protocol.HIDEvent` JSON 协议，实现前端零改造平滑切换。
3. **APFS 热缓存定时刷新器**：
   - 为核心仓库主干分支配置每小时后台增量预编译任务，保持 `/Volumes/FastNVMe/WarmCache/<Scheme>` 始终处于最新提交，保障开发者分支 90%+ 编译缓存命中率。
4. **对象存储制品流转**：
   - `mac-worker` 构建完成后调用 MinIO S3 Presigned URL 上传 `.app.zip`，运行节点唤醒预热实例时通过千兆/万兆内网拉取解压（< 1.5s）。

---

## 阶段三：多机集群弹性调度与研发协同生态（建议周期：3~4 周）

**目标**：面向多研发团队高并发场景，完善多机标签路由、远程诊断与 Git PR 自动化集成。

1. **持久化存储与多节点标签调度**：
   - 控制面存储引擎从内存 `ControlStore` 升级为 PostgreSQL + Redis（接口保持兼容），支持按 Xcode 版本（如 `16.2` / `16.3`）、芯片型号与区域标签进行亲和调度。
2. **手机端崩溃堆栈与云端录屏分享**：
   - 接入 LiveKit Egress 自动录制验收操作视频（MP4），在会话结束后回写至构建详情页；自动解析 `~/Library/Logs/DiagnosticReports/*.ips` 崩溃日志推送到手机端日志抽屉。
3. **GitHub / GitLab PR 机器人集成**：
   - 监听 Pull Request Webhook 自动触发免签构建，构建完成后在 PR 下评论附带**手机扫码即测二维码卡片**，产品/QA/设计无需安装 Xcode 或配置 UDID 即可直接在手机端验收每一次代码提交。

---

## 硬件容量与成本起步建议

| 规模阶段 | 推荐硬件拓扑 | 并发能力评估 |
| :--- | :--- | :--- |
| **中小团队起步（推荐）** | **2 台 Mac mini (M4 Pro, 64GB, 2TB SSD, 10GbE)** + **1 台 Linux 云主机 (8C16G, 50Mbps)** | 2 路并发构建 + **12~16 路并发 iOS 手机实时预览** 或 **4 路并发 macOS 独立 VM 预览** |
| **中大型团队高峰扩容** | 本地 Mac mini 机柜承担日常基线流量 + **AWS EC2 Mac / Scaleway Apple Silicon** 裸金属弹性扩容 | 调度器在本地节点配额水位超过 80% 时自动溢出至公有云裸金属节点 |
