# AppHall Cloud Preview (`apple-cloud-preview`)

**iOS / macOS App 云端极速免签构建与手机端实时模拟验证平台**

本目录为独立自包含子工程，完整落地了「云端免证书快速构建 iOS / macOS 应用、按需唤醒隔离沙箱、并在手机浏览器内低延迟观看与触控交互验证」的核心闭环，包含：

- **云端控制面 (`control-plane/`)**：零外部依赖 Go 1.24 服务，负责构建任务队列、**构建与运行解耦调度**、**Apple macOS SLA 单机最多 2 个 VM 强配额校验**、RFC 7519 **LiveKit SFU JWT 签发**、RFC 6455 **WebSocket 双向控制/画面中继**，以及空闲超时自动回收（Idle Reaper）。
- **Apple Silicon 节点 Agent (`mac-worker/`)**：支持 **`darwin` 真机模式**（生成与执行 APFS `cp -c` 热缓存克隆、免签 `xcodebuild`、`xcrun simctl`、`facebook/idb` 与 `cirruslabs/tart` 生命周期命令）及 **`simulated` 仿真模式**（可在任意 Linux/CI 环境完整跑通构建、推流、触控、悬停与右键菜单交互）。
- **macOS 原生流化守护进程 (`mac-streamer/`)**：Swift 5.10 Package（macOS 13+），实现基于 `ScreenCaptureKit` 的零拷贝窗口与进程音频采集、`VideoToolbox` 硬件零 B 帧 H.264 编码，以及 `CGEvent` + `AXUIElement` 虚拟触控板/键盘注入与窗口聚焦追踪。
- **Web 控制台与手机端 H5/PWA 预览器 (`web/`)**：
  - `/`：PC 端构建控制台（免签构建触发、构建阶段耗时统计、集群配额水位监控、ISO/IEC 18004 原生可扫 SVG 二维码、内嵌手机视口懒加载调试）。
  - `/m.html`：手机端 H5/PWA 沉浸式预览器（iOS 直触 + Home/旋转/摇一摇/原生键盘同步/实时 `os_log` 抽屉；macOS 专属**虚拟触控板悬停光标**、**双指右键菜单 (`NSMenu`)**、**窗口自动聚焦 (Auto-Fit)** 与 `⌘/⌥/⌃/Esc/Tab` 快捷栏）。
- **容器与 Mac 节点一键部署 (`deploy/`)**：含 `docker-compose.yml`（Control Plane + LiveKit SFU + 加固 COTURN + MinIO）及 Apple Silicon Mac mini 初始化与 Tart 黄金镜像制作脚本。

---

## 目录结构

```text
apple-cloud-preview/
├── go.mod                                # 零外部依赖 Go 1.24 模块
├── protocol/
│   └── types.go                          # 构建、Apple SLA 配额、会话与 HID 信令共享协议
├── control-plane/
│   ├── livekit_jwt.go                    # HS256 LiveKit SFU JWT 签发与校验
│   ├── ws.go                             # RFC 6455 WebSocket 升级/客户端与房间中继 Hub
│   ├── store.go                          # 状态机、解耦调度、SLA<=2 VM 配额与空闲回收
│   ├── server.go                         # HTTP REST API、WS 路由与静态页面托管
│   ├── server_test.go                    # 控制面单元与并发竞态测试
│   └── cmd/control-plane/main.go         # 控制面服务入口
├── mac-worker/
│   ├── darwin_toolchain.go               # APFS CoW / xcodebuild / simctl / Tart / idb 命令编排
│   ├── simulator_engine.go               # 交互式 iOS / macOS 沙箱运行态引擎（支持 HID 闭环）
│   ├── agent.go                          # Mac Worker 节点注册、心跳、构建与流化守护进程
│   ├── agent_test.go                     # Worker 工具链与端到端联调测试
│   └── cmd/mac-worker/main.go            # Worker 节点入口
├── mac-streamer/                         # macOS 13+ 原生 Swift 采集与硬件编码工程
│   ├── Package.swift
│   └── Sources/MacStreamer/
│       ├── CaptureEngine.swift           # ScreenCaptureKit 窗口级零拷贝 + 独立进程音频采集
│       ├── H264HardwareEncoder.swift     # VideoToolbox 零 B 帧低延迟 H.264 硬件编码器
│       ├── HIDInjector.swift             # CGEvent 触控板/快捷键/Unicode 注入 + AXUIElement
│       └── main.swift
├── web/                                  # 无构建依赖的原生 ES Module Web 端与手机端 H5/PWA
│   ├── index.html                        # PC 端构建与集群验证台
│   ├── m.html                            # 手机端 H5/PWA 实时流化预览器
│   ├── manifest.webmanifest              # PWA 独立全屏应用配置
│   ├── styles/{tokens,console,mobile}.css
│   └── js/{qrcode-svg,renderer,console,mobile-viewer}.js
├── deploy/
│   ├── Dockerfile.control-plane
│   ├── docker-compose.yml                # Control Plane + LiveKit + COTURN + MinIO
│   ├── livekit.yaml                      # LiveKit SFU 低延迟配置
│   ├── turnserver.conf                   # 加固 COTURN 配置（禁止转发至 RFC1918 内网）
│   └── mac-bootstrap/
│       ├── setup-mac-node.sh             # Apple Silicon Mac mini 节点初始化脚本
│       └── build-tart-golden-image.sh    # Tart macOS Sequoia Kiosk 黄金镜像构建脚本
├── scripts/
│   ├── start-demo.sh                     # 一键启动本地控制面 + 仿真 M4 Pro 节点
│   └── verify-e2e.sh                     # 7 阶段全自动端到端验证脚本
└── docs/
    ├── ARCHITECTURE.md                   # 系统架构与五大核心技术难点详解
    ├── IMPLEMENTATION_PLAN.md            # 三阶段实施路线图与硬件容量规划
    ├── API_PROTOCOL.md                   # REST API 与 WebSocket/HID 信令协议规范
    └── VERIFICATION.md                   # 测试矩阵与端到端验证报告
```

---

## 快速启动与体验

### 1. 本地一键启动（Linux / macOS 均可直接运行）

```bash
cd apple-cloud-preview
./scripts/start-demo.sh
```

启动后访问：
- **构建与集群验证台**：`http://localhost:8090/`
- **手机端 iOS 实时预览页**：`http://localhost:8090/m.html?build=bld-ios-finpulse`
- **手机端 macOS 实时预览页（含虚拟触控板）**：`http://localhost:8090/m.html?build=bld-mac-deskflow`

### 2. 运行全自动 7 阶段端到端验证

```bash
cd apple-cloud-preview
./scripts/verify-e2e.sh
```

该脚本会自动验证：
1. Go 全部单元与并发竞态测试（`go test -race ./...`）
2. 原生 Apple Silicon（`GOOS=darwin GOARCH=arm64`）与 Linux 交叉编译产物
3. 控制面与模拟 Apple M4 Pro 节点注册组网
4. 免签极速构建流水线及**构建完成后立即释放算力且 0 运行态空转**的解耦机制
5. **Apple SLA 单物理机最多 2 个并发 macOS Tart VM 强限制**（第 3 路返回 HTTP 429，同时 iOS Simulator 槽位仍可正常并发分配）
6. 预览关闭后的沙箱销毁与 100% 槽位回收
7. Web 控制台、手机端 H5/PWA 与 QR 编码资源可达性

### 3. 生产环境部署（云端 Linux 控制面 + Apple Silicon Mac mini 集群）

1. 在 Linux 云主机启动控制面、LiveKit SFU、COTURN 与 MinIO：
   ```bash
   cd apple-cloud-preview/deploy
   docker compose up -d
   ```
2. 在每台 Apple Silicon Mac mini 上初始化节点环境与 Tart 黄金镜像：
   ```bash
   ./deploy/mac-bootstrap/setup-mac-node.sh
   ./deploy/mac-bootstrap/build-tart-golden-image.sh
   /usr/local/bin/mac-worker --mode=darwin --control-plane=http://<CLOUD_HOST>:8090
   ```

---

## 详细技术文档索引

- 架构设计与核心技术攻克：[docs/ARCHITECTURE.md](./docs/ARCHITECTURE.md)
- 分阶段实施计划与硬件容量评估：[docs/IMPLEMENTATION_PLAN.md](./docs/IMPLEMENTATION_PLAN.md)
- REST API 与 HID 控制协议文档：[docs/API_PROTOCOL.md](./docs/API_PROTOCOL.md)
- 自动化与交互验证报告：[docs/VERIFICATION.md](./docs/VERIFICATION.md)
