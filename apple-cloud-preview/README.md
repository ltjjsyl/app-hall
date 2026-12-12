# AppHall Cloud Preview (`apple-cloud-preview`)

**iOS / macOS App 云端极速免签构建与手机端实时模拟验证平台**

本目录为独立自包含子工程，完整落地了「云端免证书快速构建 iOS / macOS 应用、按需唤醒隔离沙箱、并在手机浏览器内低延迟观看与触控交互验证」的核心闭环，包含：

- **云端控制面 (`control-plane/`)**：零外部依赖 Go 1.24 服务，负责构建任务队列、**构建与运行解耦调度**、**Apple macOS SLA 单机最多 2 个 VM 强配额校验**、RFC 7519 **LiveKit SFU JWT 签发**、RFC 6455 **WebSocket 双向控制/画面中继**，以及空闲超时自动回收（Idle Reaper）。
- **混合算力节点 Agent (`mac-worker/`)**：支持三种执行模式无缝共存于同一控制面：
  - **`--mode=darwin`**（Apple Silicon Mac 物理机）：原生 APFS `cp -c` 热缓存克隆、免签 `xcodebuild`、`xcrun simctl`、`facebook/idb` 与 `cirruslabs/tart` 生命周期编排；
  - **`--mode=simbox`**（Ubuntu `x86_64` Linux 节点，基于 [`anshpay/simbox`](https://github.com/anshpay/simbox)）：通过独立子进程调用 `simbox dev build`（`xtool` + 3.1 GiB 精简 SDK 零 VM 增量编 iOS App）、`simbox turbo thaw/freeze/serve`（`<300ms` cgroup v2 零 CPU 冻醒与 H.264 推流）、`simbox native tap/type/rotate` 触控注入，以及 `simbox vm wake/standby`（316ms 秒醒 macOS KVM）；
  - **`--mode=simulated`**（零依赖仿真模式）：可在任意 Linux/CI 环境完整跑通构建、推流、触控、悬停与右键菜单交互。
- **macOS 原生流化守护进程 (`mac-streamer/`)**：Swift 5.10 Package（macOS 13+），实现基于 `ScreenCaptureKit` 的零拷贝窗口与进程音频采集、`VideoToolbox` 硬件零 B 帧 H.264 编码，以及 `CGEvent` + `AXUIElement` 虚拟触控板/键盘注入与窗口聚焦追踪。
- **Web 控制台与手机端 H5/PWA 预览器 (`web/`)**：
  - `/`：PC 端构建控制台（免签构建触发、构建阶段耗时统计、混合集群配额水位监控、ISO/IEC 18004 原生可扫 SVG 二维码、内嵌手机视口懒加载调试）。
  - `/m.html`：手机端 H5/PWA 沉浸式预览器（iOS 直触 + Home/旋转/摇一摇/原生键盘同步/实时 `os_log` 抽屉；macOS 专属**虚拟触控板悬停光标**、**双指右键菜单 (`NSMenu`)**、**窗口自动聚焦 (Auto-Fit)** 与 `⌘/⌥/⌃/Esc/Tab` 快捷栏）。
- **容器与双平台节点一键部署 (`deploy/`)**：含 `docker-compose.yml`（Control Plane + LiveKit SFU + 加固 COTURN + MinIO）、Apple Silicon Mac mini 脚本及 Ubuntu `simbox` 节点脚本。

---

## 目录结构

```text
apple-cloud-preview/
├── go.mod                                # 零外部依赖 Go 1.24 模块
├── protocol/
│   └── types.go                          # 构建、WorkerMode、Apple SLA 配额、会话与 HID 信令共享协议
├── control-plane/
│   ├── livekit_jwt.go                    # HS256 LiveKit SFU JWT 签发与校验
│   ├── ws.go                             # RFC 6455 WebSocket 升级/客户端与房间中继 Hub
│   ├── store.go                          # 状态机、解耦调度、SLA<=2 VM 配额与空闲回收
│   ├── server.go                         # HTTP REST API、WS 路由与静态页面托管
│   ├── server_test.go                    # 控制面单元与并发竞态测试
│   └── cmd/control-plane/main.go         # 控制面服务入口
├── mac-worker/
│   ├── darwin_toolchain.go               # macOS: APFS CoW / xcodebuild / simctl / Tart / idb 编排
│   ├── simbox_toolchain.go               # Ubuntu: simbox dev / native / turbo / vm 子进程编排
│   ├── simulator_engine.go               # 交互式 iOS / macOS 沙箱运行态引擎（支持 HID 闭环）
│   ├── agent.go                          # 多模式 Worker 节点注册、心跳、构建与流化守护进程
│   ├── agent_test.go                     # Darwin 工具链与端到端联调测试
│   ├── simbox_test.go                    # Ubuntu simbox 模式命令构造、HID 注入与 E2E 测试
│   └── cmd/mac-worker/main.go            # Worker 节点入口（支持 --mode=simulated|darwin|simbox）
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
│   ├── mac-bootstrap/
│   │   ├── setup-mac-node.sh             # Apple Silicon Mac mini 节点初始化脚本
│   │   └── build-tart-golden-image.sh    # Tart macOS Sequoia Kiosk 黄金镜像构建脚本
│   └── linux-bootstrap/
│       └── setup-ubuntu-simbox.sh        # Ubuntu x86_64 simbox 节点一键初始化脚本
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
1. Go 全部单元与并发竞态测试（`go test -count=1 -race ./...`，含 `darwin` 与 `simbox` 双后端测试）
2. 原生 Apple Silicon（`GOOS=darwin GOARCH=arm64`）与 Linux 交叉编译产物
3. 控制面与模拟 Apple M4 Pro 节点注册组网
4. 免签极速构建流水线及**构建完成后立即释放算力且 0 运行态空转**的解耦机制
5. **Apple SLA 单物理机最多 2 个并发 macOS VM 强限制**（第 3 路返回 HTTP 429，同时 iOS Simulator 槽位仍可正常并发分配）
6. 预览关闭后的沙箱销毁与 100% 槽位回收
7. Web 控制台、手机端 H5/PWA 与 QR 编码资源可达性

### 3. 生产/真机节点部署（支持 Mac mini 与 Ubuntu `simbox` 混合组网）

1. 在 Linux 云主机启动控制面、LiveKit SFU、COTURN 与 MinIO：
   ```bash
   cd apple-cloud-preview/deploy
   docker compose up -d
   ```
2. **接入 Apple Silicon Mac mini 节点（合规/存量复杂 Xcode 工程推荐）**：
   ```bash
   ./deploy/mac-bootstrap/setup-mac-node.sh
   ./deploy/mac-bootstrap/build-tart-golden-image.sh
   /usr/local/bin/mac-worker --mode=darwin --control-plane=http://<CLOUD_HOST>:8090
   ```
3. **接入 Ubuntu `x86_64` `simbox` 节点（个人/内部低成本零 Mac 方案）**：
   ```bash
   XCODE_XIP=/path/to/Xcode.xip FETCH_RUNTIME=1 ./deploy/linux-bootstrap/setup-ubuntu-simbox.sh
   /usr/local/bin/mac-worker \
     --mode=simbox \
     --simbox-bin=/opt/apphall/simbox-venv/bin/simbox \
     --simbox-device=iphone18 \
     --simbox-gpu=auto \
     --control-plane=http://<CLOUD_HOST>:8090
   ```

---

## 详细技术文档索引

- 架构设计与核心技术攻克：[docs/ARCHITECTURE.md](./docs/ARCHITECTURE.md)
- 分阶段实施计划与硬件容量评估：[docs/IMPLEMENTATION_PLAN.md](./docs/IMPLEMENTATION_PLAN.md)
- REST API 与 HID 控制协议文档：[docs/API_PROTOCOL.md](./docs/API_PROTOCOL.md)
- 自动化与交互验证报告：[docs/VERIFICATION.md](./docs/VERIFICATION.md)
