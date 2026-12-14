# REST API 与实时控制信令协议规范

本文档描述 `apple-cloud-preview` 控制面（`control-plane`）、Apple Silicon 节点（`mac-worker`）与手机端 H5/PWA（`web/m.html`）之间的完整通信接口。

---

## 1. HTTP REST API

### 1.1 集群健康与配额概览
- `GET /api/v1/health`
- 返回当前在线 Mac 节点数、活跃编译槽位、iOS 模拟器空闲配额、macOS VM 空闲配额（含 `apple_sla_max_vm_host: 2`）及活跃手机预览会话数。

### 1.2 Mac 节点管理
- `GET /api/v1/workers` — 列出所有已注册 Apple Silicon 节点及实时水位。
- `POST /api/v1/workers/register` — 节点启动注册或心跳上报。若上报的 `max_macos_slots > 2`，控制面会强制钳制为 `2`。
- `POST /api/v1/workers/{id}/poll` — 节点轮询领取待销毁沙箱列表（`stop_sandboxes`）、优先拉起的手机预览会话（`session_task`）或排队中的构建任务（`build_task`）。

### 1.3 免签构建流水线
- `GET /api/v1/builds` — 获取构建制品列表（按时间倒序）。
- `POST /api/v1/builds` — 发起新构建：
  ```json
  {
    "app_name": "PulsePay iOS",
    "bundle_id": "com.apphall.pulsepay.ios",
    "platform": "ios_simulator",
    "repo_url": "https://github.com/ltjjsyl/pulsepay-ios.git",
    "branch": "main",
    "scheme": "PulsePayApp",
    "target_device": "iPhone 16 Pro (iOS 18.2)",
    "use_warm_cache": true
  }
  ```
  `platform` 可选值为 `ios_simulator` 或 `macos_vm`。
- `GET /api/v1/builds/{id}` — 查询单次构建状态、各阶段耗时明细与构建日志。
- `POST /api/v1/builds/{id}/progress` — 由 `mac-worker` 回调构建进度；当 `status` 到达 `ready` 或 `failed` 时，控制面立即释放该节点构建槽位。

### 1.4 按需手机预览会话
- `GET /api/v1/sessions` — 列出所有预览会话。
- `POST /api/v1/sessions` — 当手机打开预览链接时，按需分配预热沙箱并签发 LiveKit JWT：
  ```json
  { "build_id": "bld-mac-deskflow" }
  ```
  若目标为 `macos_vm` 且所有物理 Mac 的 2 个 VM 槽位已满，返回 **HTTP 429 Too Many Requests**。
- `GET /api/v1/sessions/{id}` — 查询会话详情（含 `livekit_url`、`livekit_room`、`livekit_token`、`relay_ws_path`）。
- `DELETE /api/v1/sessions/{id}` — 主动结束预览，立即释放槽位并向对应 `mac-worker` 下发沙箱销毁指令。

### 1.5 云端反馈改码、原位热更新、版本回滚与 PR 草案
- `GET /api/v1/feedback` — 获取所有闭环反馈迭代记录（含 Unified Diff、自愈编译轮次与 PR 草案）。
- `POST /api/v1/feedback` — 从手机预览器或 Web 控制台提交修改意见，触发「AI 改码 → 增量编译自愈 → 原位热更新」全自动闭环：
  ```json
  {
    "session_id": "ses-a1b2c3d4",
    "build_id": "bld-ios-finpulse",
    "comment": "把主按钮改成翡翠绿大圆角，文案改为「立即确认」",
    "element_id": "btn_pulse_action",
    "simulate_compile_error": false
  }
  ```
- `GET /api/v1/feedback/{id}` — 查询单次反馈的实时状态（`received` / `coding` / `verifying_build` / `hot_reloaded` / `failed`）、自愈次数与生成的 Unified Diff。
- `GET /api/v1/builds/{id}/revisions` — 查询某应用迭代线的完整 `v1..vN` 不可变版本时间轴。
- `POST /api/v1/sessions/{id}/rollback` — 不断开手机 WebSocket 连接，直接将运行中沙箱原位回滚至指定版本（`{"revision": 1}`）。
- `POST /api/v1/feedback/{id}/pr` — 一键生成标准 GitHub Pull Request 草案（分支 `preview/<root-build-id>`、改动摘要、Unified Diff 与手机扫码链接）。

---

## 2. LiveKit WebRTC JWT 规范

由 `control-plane/livekit_jwt.go` 采用 **HS256** 签名，Payload 遵循 LiveKit 官方 `VideoGrant` 规范：

```json
{
  "iss": "APPHALL_LK_KEY",
  "sub": "mobile-3f9a1b02",
  "jti": "ses-a1b2c3d4-mobile-3f9a1b02",
  "iat": 1765000000,
  "nbf": 1764999995,
  "exp": 1765001200,
  "video": {
    "roomJoin": true,
    "room": "room-ses-a1b2c3d4",
    "canPublish": false,
    "canSubscribe": true,
    "canPublishData": true
  }
}
```

---

## 3. 实时画面与反向 HID 触控协议（WebSocket / DataChannel）

端点：`GET /api/v1/sessions/{id}/ws?role=viewer|worker`

### 3.1 手机端上行控制事件 (`type = "hid_event"`)

所有屏幕坐标采用归一化区间 `[0.0, 1.0]`，屏蔽不同手机屏幕分辨率与 DPR 差异：

| `hid.type` | 适用平台 | 核心字段 | 语义说明 |
| :--- | :--- | :--- | :--- |
| `touch_down` / `touch_move` / `touch_up` | iOS（及 macOS 直触模式） | `x`, `y` | 1:1 屏幕触摸按下、滑动与抬起 |
| `mouse_move_rel` | macOS 虚拟触控板 | `dx`, `dy` | 相对位移移动虚拟光标，触发 `onHover` 悬停态 |
| `mouse_click` | macOS 触控板/直触 | `button` (`left`\|`right`), 可选 `x`, `y` | 左键单击或双指右键唤起 `NSMenu` |
| `mouse_scroll` | macOS / iOS | `dx`, `dy` | 双指平滑滚轮滚动 |
| `key_combo` | macOS / iOS | `key`, `modifiers` (`["cmd","opt","ctrl"]`) | 组合快捷键（如 `⌘N`、`⌘W`、`Esc`、`Tab`） |
| `text_input` | iOS & macOS | `text` | 手机原生软键盘批量文本注入（支持中文 IME） |
| `system_action` | iOS & macOS | `action` (`home`\|`rotate`\|`shake`\|`focus_window`\|`ping`) | 设备物理按键、窗口聚焦开关与 RTT 心跳探针 |

### 3.2 Mac 端下行消息

- `type = "frame_state"`：携带最新视口状态、活跃控件列表、macOS 虚拟光标位置、悬停控件 ID、`AXUIElement` 活跃窗口矩形（`focused_window`）、右键菜单状态及客户端时间戳回显（`ack_client_ts`，用于计算端到端 RTT）。
- `type = "console_log"`：实时流式推送模拟器/沙箱 `os_log` 与标准输出日志。
- `type = "session_event"`：会话连接就绪、空闲超时自动回收（`idle_timeout_reclaimed`）或主动结束通知。
