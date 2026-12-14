package macworker

import (
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/ltjjsyl/app-hall/apple-cloud-preview/protocol"
)

// SimulatedSandbox models a live interactive iOS Simulator or macOS Tart VM guest runtime.
// It processes real HID events sent from the mobile viewer over WebSocket/DataChannel
// and produces updated 60fps-ready FrameStates + Apple `os_log` telemetry lines.
type SimulatedSandbox struct {
	mu            sync.Mutex
	session       protocol.PreviewSession
	seq           int64
	orientation   string
	activeScreen  string
	activeSection string
	cursorX       float64
	cursorY       float64
	hoveredID     string
	windowAutoFit bool
	focusedWin    protocol.Rect
	contextMenu   *protocol.ContextMenu
	inputText     string
	scrollOffset  float64
	metricValue   int
	toggles       map[string]bool
	openTabs      []string
	activeDocTab  string
	statusBanner  string
	revision      int
	commitSHA     string
	theme         *protocol.UIThemeOverrides
	touchStartX   float64
	touchStartY   float64
}

func NewSimulatedSandbox(sess protocol.PreviewSession) *SimulatedSandbox {
	sb := &SimulatedSandbox{
		session:      sess,
		orientation:  "portrait",
		activeScreen: "app",
		cursorX:      0.48,
		cursorY:      0.46,
		revision:     1,
		commitSHA:    "base0001",
		focusedWin:   protocol.Rect{X: 0.06, Y: 0.07, W: 0.88, H: 0.86},
		toggles: map[string]bool{
			"metal_hud":   true,
			"net_shaping": false,
			"faceid_mock": true,
		},
	}

	if sess.Platform == protocol.PlatformMacOS {
		sb.orientation = "landscape"
		sb.activeSection = "canvas"
		sb.openTabs = []string{"MainBoard.flow", "Inspector.swift"}
		sb.activeDocTab = "MainBoard.flow"
		sb.inputText = "macOS Sequoia 云端沙箱就绪 — 支持触控板悬停与右键菜单"
		sb.metricValue = 98
		sb.statusBanner = "Tart VM Isolated • CGVirtualDisplay 1280×800 HiDPI"
	} else {
		sb.activeSection = "overview"
		sb.inputText = "手机原生键盘同步输入测试"
		sb.metricValue = 12840
		sb.statusBanner = "arm64 Native Simulator • Zero-Sign Build"
	}
	return sb
}

// ApplyHotReload updates the running app in place with a new cloud-built revision
// without restarting the simulator or disconnecting the mobile WebSocket stream.
func (s *SimulatedSandbox) ApplyHotReload(task protocol.HotReloadTask) protocol.FrameState {
	s.mu.Lock()
	if task.Revision > 0 {
		s.revision = task.Revision
	}
	if task.CommitSHA != "" {
		s.commitSHA = task.CommitSHA
	}
	if task.Overrides != nil {
		ov := *task.Overrides
		s.theme = &ov
		if ov.TitleBanner != "" {
			s.statusBanner = ov.TitleBanner
		}
		if ov.CustomNote != "" {
			s.inputText = ov.CustomNote
		}
	} else {
		// Rolling back to v1 baseline resets theme overrides cleanly
		s.theme = nil
		if s.session.Platform == protocol.PlatformMacOS {
			s.statusBanner = "Tart VM Isolated • CGVirtualDisplay 1280×800 HiDPI"
			s.inputText = "macOS Sequoia 云端沙箱就绪 — 支持触控板悬停与右键菜单"
		} else {
			s.statusBanner = "arm64 Native Simulator • Zero-Sign Build"
			s.inputText = "手机原生键盘同步输入测试"
		}
	}
	s.mu.Unlock()
	return s.Snapshot(0)
}

// Snapshot generates the full FrameState with hit-tested interactive UI elements.
func (s *SimulatedSandbox) Snapshot(ackClientTs int64) protocol.FrameState {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.seq++
	vw, vh := s.session.ViewportWidth, s.session.ViewportHeight
	if s.session.Platform == protocol.PlatformIOS && s.orientation == "landscape" {
		vw, vh = vh, vw
	}

	elems := s.buildElementsLocked()
	// Reflect hot-reloaded primary CTA label immediately in hit-testable UI elements
	if s.theme != nil && s.theme.PrimaryButtonLabel != "" {
		for i := range elems {
			if elems[i].ID == "btn_pulse_action" || elems[i].ID == "mac_new_tab" {
				elems[i].Label = s.theme.PrimaryButtonLabel
			}
		}
	}

	s.hoveredID = ""
	if s.session.Platform == protocol.PlatformMacOS {
		for i := range elems {
			if hitRect(s.cursorX, s.cursorY, elems[i].Bounds) {
				elems[i].Hovered = true
				s.hoveredID = elems[i].ID
			}
		}
	}

	togglesCopy := make(map[string]bool, len(s.toggles))
	for k, v := range s.toggles {
		togglesCopy[k] = v
	}

	var menuCopy *protocol.ContextMenu
	if s.contextMenu != nil && s.contextMenu.Visible {
		mc := *s.contextMenu
		mc.Items = append([]string(nil), s.contextMenu.Items...)
		menuCopy = &mc
	}

	var themeCopy *protocol.UIThemeOverrides
	if s.theme != nil {
		tc := *s.theme
		themeCopy = &tc
	}

	return protocol.FrameState{
		SessionID:      s.session.ID,
		Platform:       s.session.Platform,
		Seq:            s.seq,
		AckClientTs:    ackClientTs,
		ServerTs:       time.Now().UnixMilli(),
		Orientation:    s.orientation,
		ViewportW:      vw,
		ViewportH:      vh,
		AppName:        s.session.AppName,
		ActiveScreen:   s.activeScreen,
		CursorX:        s.cursorX,
		CursorY:        s.cursorY,
		HoveredID:      s.hoveredID,
		FocusedWindow:  s.focusedWin,
		WindowAutoFit:  s.windowAutoFit,
		ContextMenu:    menuCopy,
		InputText:      s.inputText,
		ScrollOffset:   s.scrollOffset,
		MetricValue:    s.metricValue,
		ToggleStates:   togglesCopy,
		OpenTabs:       append([]string(nil), s.openTabs...),
		ActiveTab:      s.activeSection,
		StatusBanner:   s.statusBanner,
		Revision:       s.revision,
		CommitSHA:      s.commitSHA,
		Theme:          themeCopy,
		Elements:       elems,
		EncoderCodec:   "H.264 (VideoToolbox Zero-B)",
		CaptureBackend: "ScreenCaptureKit 60fps",
	}
}

func (s *SimulatedSandbox) buildElementsLocked() []protocol.UIElement {
	if s.session.Platform == protocol.PlatformMacOS {
		return s.buildMacElementsLocked()
	}
	return s.buildIOSElementsLocked()
}

func (s *SimulatedSandbox) buildIOSElementsLocked() []protocol.UIElement {
	if s.activeScreen == "springboard" {
		return []protocol.UIElement{
			{
				ID:       "ios_reopen_app",
				Kind:     "app_icon",
				Label:    s.session.AppName,
				Subtitle: "点击返回运行中的应用",
				Active:   true,
				Bounds:   protocol.Rect{X: 0.10, Y: 0.16, W: 0.24, H: 0.14},
			},
			{
				ID:       "ios_settings_icon",
				Kind:     "app_icon",
				Label:    "系统设置",
				Subtitle: "iOS 18.2 Simulator",
				Bounds:   protocol.Rect{X: 0.40, Y: 0.16, W: 0.24, H: 0.14},
			},
		}
	}

	if s.activeScreen == "debug_sheet" {
		return []protocol.UIElement{
			{
				ID:     "debug_reload",
				Kind:   "button",
				Label:  "热重载 SwiftUI 视图树 (Inject)",
				Active: true,
				Bounds: protocol.Rect{X: 0.10, Y: 0.34, W: 0.80, H: 0.08},
			},
			{
				ID:     "debug_toggle_hud",
				Kind:   "switch",
				Label:  "显示 Metal 60fps 渲染帧率 HUD",
				Active: s.toggles["metal_hud"],
				Bounds: protocol.Rect{X: 0.10, Y: 0.45, W: 0.80, H: 0.08},
			},
			{
				ID:     "debug_close",
				Kind:   "button",
				Label:  "关闭开发者菜单",
				Bounds: protocol.Rect{X: 0.10, Y: 0.58, W: 0.80, H: 0.08},
			},
		}
	}

	return []protocol.UIElement{
		// Interactive quick action button
		{
			ID:       "btn_pulse_action",
			Kind:     "button",
			Label:    "+ 触发实时数据脉冲",
			Subtitle: fmt.Sprintf("当前计数: %d", s.metricValue),
			Active:   true,
			Bounds:   protocol.Rect{X: 0.07, Y: 0.35, W: 0.86, H: 0.075},
		},
		// Interactive IME text field
		{
			ID:       "input_ios_note",
			Kind:     "input",
			Label:    "SwiftUI TextField",
			Value:    s.inputText,
			Subtitle: "可使用底部「键盘输入」同步手机原生输入法",
			Bounds:   protocol.Rect{X: 0.07, Y: 0.45, W: 0.86, H: 0.075},
		},
		// Toggle switches
		{
			ID:     "toggle_metal",
			Kind:   "switch",
			Label:  "Metal GPU 零拷贝采集加速",
			Active: s.toggles["metal_hud"],
			Bounds: protocol.Rect{X: 0.07, Y: 0.56, W: 0.86, H: 0.07},
		},
		{
			ID:     "toggle_faceid",
			Kind:   "switch",
			Label:  "FaceID 生物识别沙箱模拟通过",
			Active: s.toggles["faceid_mock"],
			Bounds: protocol.Rect{X: 0.07, Y: 0.65, W: 0.86, H: 0.07},
		},
		{
			ID:     "toggle_net",
			Kind:   "switch",
			Label:  "5G 弱网抖动补偿 (WebRTC NACK/PLC)",
			Active: s.toggles["net_shaping"],
			Bounds: protocol.Rect{X: 0.07, Y: 0.74, W: 0.86, H: 0.07},
		},
		// Bottom iOS TabBar
		{
			ID:     "tab_overview",
			Kind:   "tab",
			Label:  "概览",
			Active: s.activeSection == "overview",
			Bounds: protocol.Rect{X: 0.04, Y: 0.88, W: 0.30, H: 0.09},
		},
		{
			ID:     "tab_analytics",
			Kind:   "tab",
			Label:  "遥测",
			Active: s.activeSection == "analytics",
			Bounds: protocol.Rect{X: 0.35, Y: 0.88, W: 0.30, H: 0.09},
		},
		{
			ID:     "tab_settings",
			Kind:   "tab",
			Label:  "沙箱",
			Active: s.activeSection == "settings",
			Bounds: protocol.Rect{X: 0.66, Y: 0.88, W: 0.30, H: 0.09},
		},
	}
}

func (s *SimulatedSandbox) buildMacElementsLocked() []protocol.UIElement {
	elems := []protocol.UIElement{
		// macOS Window Traffic Lights
		{ID: "tl_close", Kind: "traffic_light", Label: "Close", Bounds: protocol.Rect{X: 0.075, Y: 0.09, W: 0.022, H: 0.032}},
		{ID: "tl_min", Kind: "traffic_light", Label: "Minimize", Bounds: protocol.Rect{X: 0.100, Y: 0.09, W: 0.022, H: 0.032}},
		{ID: "tl_zoom", Kind: "traffic_light", Label: "ZoomFocus", Bounds: protocol.Rect{X: 0.125, Y: 0.09, W: 0.022, H: 0.032}},

		// Top macOS Toolbar Buttons (Hover-reactive!)
		{
			ID:     "mac_new_tab",
			Kind:   "button",
			Label:  "+ 新建画布 (⌘N)",
			Active: true,
			Bounds: protocol.Rect{X: 0.30, Y: 0.085, W: 0.17, H: 0.052},
		},
		{
			ID:     "mac_run_verify",
			Kind:   "button",
			Label:  "▶ 运行构建校验",
			Bounds: protocol.Rect{X: 0.49, Y: 0.085, W: 0.17, H: 0.052},
		},
		{
			ID:     "mac_autofit_btn",
			Kind:   "button",
			Label:  "⤢ 窗口聚焦",
			Active: s.windowAutoFit,
			Bounds: protocol.Rect{X: 0.78, Y: 0.085, W: 0.14, H: 0.052},
		},

		// Left Sidebar Navigation (AppKit NSSplitView)
		{
			ID:     "side_canvas",
			Kind:   "sidebar",
			Label:  "交互画布工作台",
			Active: s.activeSection == "canvas",
			Bounds: protocol.Rect{X: 0.075, Y: 0.18, W: 0.19, H: 0.07},
		},
		{
			ID:     "side_inspector",
			Kind:   "sidebar",
			Label:  "AXUIElement 节点树",
			Active: s.activeSection == "inspector",
			Bounds: protocol.Rect{X: 0.075, Y: 0.27, W: 0.19, H: 0.07},
		},
		{
			ID:     "side_metrics",
			Kind:   "sidebar",
			Label:  "VideoToolbox 编码器",
			Active: s.activeSection == "metrics",
			Bounds: protocol.Rect{X: 0.075, Y: 0.36, W: 0.19, H: 0.07},
		},
		{
			ID:     "side_vm_security",
			Kind:   "sidebar",
			Label:  "Tart Kiosk 隔离策略",
			Active: s.activeSection == "security",
			Bounds: protocol.Rect{X: 0.075, Y: 0.45, W: 0.19, H: 0.07},
		},

		// Main Editor Input Box
		{
			ID:       "mac_editor_input",
			Kind:     "input",
			Label:    "NSTextView 实时文档缓冲区",
			Value:    s.inputText,
			Subtitle: fmt.Sprintf("活动标签: %s", s.activeDocTab),
			Bounds:   protocol.Rect{X: 0.30, Y: 0.26, W: 0.61, H: 0.13},
		},

		// Interactive Mac Switches / Action Cards
		{
			ID:     "mac_card_boost",
			Kind:   "card",
			Label:  "点击提升渲染基准分 (+5)",
			Value:  fmt.Sprintf("%d pts", s.metricValue),
			Bounds: protocol.Rect{X: 0.30, Y: 0.43, W: 0.29, H: 0.18},
		},
		{
			ID:     "mac_toggle_hidpi",
			Kind:   "switch",
			Label:  "HiDPI Retina 2x 虚拟显示器",
			Active: s.toggles["metal_hud"],
			Bounds: protocol.Rect{X: 0.62, Y: 0.43, W: 0.29, H: 0.18},
		},
	}

	// Add Context Menu items as clickable overlay targets when visible
	if s.contextMenu != nil && s.contextMenu.Visible {
		menuW := 0.26
		itemH := 0.062
		mx := math.Min(s.contextMenu.X, 0.70)
		my := math.Min(s.contextMenu.Y, 0.65)
		for idx, item := range s.contextMenu.Items {
			elems = append(elems, protocol.UIElement{
				ID:     fmt.Sprintf("ctx_item_%d", idx),
				Kind:   "menuitem",
				Label:  item,
				Bounds: protocol.Rect{X: mx, Y: my + float64(idx)*itemH, W: menuW, H: itemH},
			})
		}
	}

	return elems
}

// HandleHID processes a mobile touch, virtual trackpad move/click/scroll, shortcut key, or IME input,
// returning the updated FrameState and an optional Apple `os_log` line for the mobile Console drawer.
func (s *SimulatedSandbox) HandleHID(ev protocol.HIDEvent) (protocol.FrameState, string) {
	s.mu.Lock()
	var logLine string
	ts := time.Now().Format("15:04:05.000")

	switch ev.Type {
	case protocol.HIDMouseMoveRel:
		s.cursorX = clamp01(s.cursorX + ev.DX)
		s.cursorY = clamp01(s.cursorY + ev.DY)

	case protocol.HIDMouseMoveAbs:
		s.cursorX = clamp01(ev.X)
		s.cursorY = clamp01(ev.Y)

	case protocol.HIDMouseClick:
		if ev.X > 0 || ev.Y > 0 {
			s.cursorX = clamp01(ev.X)
			s.cursorY = clamp01(ev.Y)
		}
		if ev.Button == "right" {
			s.contextMenu = &protocol.ContextMenu{
				Visible: true,
				X:       s.cursorX,
				Y:       s.cursorY,
				Items: []string{
					"新建画布标签 (⌘N)",
					"切换窗口自动聚焦 (Auto-Fit)",
					"执行构建快照校验",
					"关闭当前标签页 (⌘W)",
				},
			}
			logLine = fmt.Sprintf("%s [AppKit.NSMenu] Right-click context menu opened at (%.2f, %.2f)", ts, s.cursorX, s.cursorY)
		} else {
			logLine = s.activateAtLocked(s.cursorX, s.cursorY, ts)
		}

	case protocol.HIDMouseScroll:
		s.scrollOffset = math.Max(-180, math.Min(180, s.scrollOffset+ev.DY*240))
		logLine = fmt.Sprintf("%s [NSScrollView] Smooth two-finger scroll offset=%.1fpx", ts, s.scrollOffset)

	case protocol.HIDTouchDown:
		s.touchStartX = clamp01(ev.X)
		s.touchStartY = clamp01(ev.Y)
		s.cursorX = s.touchStartX
		s.cursorY = s.touchStartY

	case protocol.HIDTouchMove:
		dy := ev.Y - s.touchStartY
		if math.Abs(dy) > 0.015 {
			s.scrollOffset = math.Max(-160, math.Min(160, s.scrollOffset+dy*120))
		}
		s.cursorX = clamp01(ev.X)
		s.cursorY = clamp01(ev.Y)

	case protocol.HIDTouchUp:
		x, y := clamp01(ev.X), clamp01(ev.Y)
		if x == 0 && y == 0 {
			x, y = s.touchStartX, s.touchStartY
		}
		dist := math.Hypot(x-s.touchStartX, y-s.touchStartY)
		if dist < 0.045 {
			logLine = s.activateAtLocked(x, y, ts)
		} else {
			logLine = fmt.Sprintf("%s [UIKit.Gesture] Swipe gesture (%.2f,%.2f)->(%.2f,%.2f) scroll=%.0f",
				ts, s.touchStartX, s.touchStartY, x, y, s.scrollOffset)
		}

	case protocol.HIDTextInput:
		cleaned := strings.TrimSpace(ev.Text)
		if cleaned != "" {
			s.inputText = cleaned
			logLine = fmt.Sprintf("%s [IME.TextInput] Injected mobile native keyboard text (%d chars): %q",
				ts, len([]rune(cleaned)), cleaned)
		}

	case protocol.HIDKeyCombo:
		logLine = s.handleKeyComboLocked(ev, ts)

	case protocol.HIDSystemAction:
		logLine = s.handleSystemActionLocked(ev.Action, ts)
	}

	s.mu.Unlock()
	frame := s.Snapshot(ev.ClientTs)
	return frame, logLine
}

func (s *SimulatedSandbox) activateAtLocked(x, y float64, ts string) string {
	// Check context menu items first if open on macOS
	if s.contextMenu != nil && s.contextMenu.Visible {
		elems := s.buildElementsLocked()
		for _, el := range elems {
			if el.Kind == "menuitem" && hitRect(x, y, el.Bounds) {
				s.contextMenu.Visible = false
				switch el.ID {
				case "ctx_item_0":
					return s.openNewMacTabLocked(ts)
				case "ctx_item_1":
					s.windowAutoFit = !s.windowAutoFit
					return fmt.Sprintf("%s [AXUIElement] Window Auto-Fit toggled -> %v", ts, s.windowAutoFit)
				case "ctx_item_2":
					s.metricValue += 10
					s.statusBanner = "校验通过 • 0 内存泄漏 • 60fps 稳定"
					return fmt.Sprintf("%s [DeskFlow.Verify] Automated UI verification passed (score=%d)", ts, s.metricValue)
				case "ctx_item_3":
					return s.closeActiveMacTabLocked(ts)
				}
			}
		}
		// Clicking outside dismisses context menu
		s.contextMenu.Visible = false
		return fmt.Sprintf("%s [AppKit.NSMenu] Dismissed context menu", ts)
	}

	elems := s.buildElementsLocked()
	for _, el := range elems {
		if !hitRect(x, y, el.Bounds) {
			continue
		}
		switch el.ID {
		// iOS interactions
		case "ios_reopen_app":
			s.activeScreen = "app"
			return fmt.Sprintf("%s [SpringBoard] Resumed foreground scene %s", ts, s.session.BundleID)
		case "debug_reload":
			s.metricValue += 100
			s.activeScreen = "app"
			s.statusBanner = "SwiftUI Hot-Reloaded in 0.4s"
			return fmt.Sprintf("%s [Inject.HotReload] Dynamic dylib view tree reloaded in 410ms", ts)
		case "debug_toggle_hud":
			s.toggles["metal_hud"] = !s.toggles["metal_hud"]
			return fmt.Sprintf("%s [MetalHUD] Overlay visibility -> %v", ts, s.toggles["metal_hud"])
		case "debug_close":
			s.activeScreen = "app"
			return fmt.Sprintf("%s [DebugSheet] Closed developer overlay", ts)
		case "btn_pulse_action":
			s.metricValue += 250
			return fmt.Sprintf("%s [FinPulse.Action] Dispatched transaction pulse -> metric=%d", ts, s.metricValue)
		case "toggle_metal":
			s.toggles["metal_hud"] = !s.toggles["metal_hud"]
			return fmt.Sprintf("%s [SwiftUI.Toggle] Metal zero-copy capture -> %v", ts, s.toggles["metal_hud"])
		case "toggle_faceid":
			s.toggles["faceid_mock"] = !s.toggles["faceid_mock"]
			return fmt.Sprintf("%s [LocalAuth] Simulated FaceID match -> %v", ts, s.toggles["faceid_mock"])
		case "toggle_net":
			s.toggles["net_shaping"] = !s.toggles["net_shaping"]
			return fmt.Sprintf("%s [WebRTC.NetEQ] 5G packet loss concealment -> %v", ts, s.toggles["net_shaping"])
		case "tab_overview":
			s.activeSection = "overview"
			return fmt.Sprintf("%s [UITabBar] Switched tab -> 概览 (overview)", ts)
		case "tab_analytics":
			s.activeSection = "analytics"
			return fmt.Sprintf("%s [UITabBar] Switched tab -> 遥测 (analytics)", ts)
		case "tab_settings":
			s.activeSection = "settings"
			return fmt.Sprintf("%s [UITabBar] Switched tab -> 沙箱 (settings)", ts)

		// macOS interactions
		case "tl_zoom", "mac_autofit_btn":
			s.windowAutoFit = !s.windowAutoFit
			return fmt.Sprintf("%s [AXUIElement] NSWindow Auto-Fit viewport -> %v", ts, s.windowAutoFit)
		case "mac_new_tab":
			return s.openNewMacTabLocked(ts)
		case "mac_run_verify":
			s.metricValue += 5
			s.statusBanner = fmt.Sprintf("Verification Passed #%d • 60.0 fps", s.metricValue)
			return fmt.Sprintf("%s [DeskFlow.Runner] Verification suite succeeded (score=%d)", ts, s.metricValue)
		case "side_canvas":
			s.activeSection = "canvas"
			return fmt.Sprintf("%s [NSSplitView] Selected sidebar -> 交互画布工作台", ts)
		case "side_inspector":
			s.activeSection = "inspector"
			return fmt.Sprintf("%s [NSSplitView] Selected sidebar -> AXUIElement 节点树", ts)
		case "side_metrics":
			s.activeSection = "metrics"
			return fmt.Sprintf("%s [NSSplitView] Selected sidebar -> VideoToolbox 编码器", ts)
		case "side_vm_security":
			s.activeSection = "security"
			return fmt.Sprintf("%s [NSSplitView] Selected sidebar -> Tart Kiosk 隔离策略", ts)
		case "mac_card_boost":
			s.metricValue += 5
			return fmt.Sprintf("%s [DeskFlow.Benchmark] GPU canvas score incremented -> %d pts", ts, s.metricValue)
		case "mac_toggle_hidpi":
			s.toggles["metal_hud"] = !s.toggles["metal_hud"]
			return fmt.Sprintf("%s [CGVirtualDisplay] HiDPI 2x backing scale -> %v", ts, s.toggles["metal_hud"])
		}
	}

	return fmt.Sprintf("%s [HID.Tap] Pointer click at normalized (%.3f, %.3f)", ts, x, y)
}

func (s *SimulatedSandbox) openNewMacTabLocked(ts string) string {
	newName := fmt.Sprintf("Canvas-%d.flow", len(s.openTabs)+1)
	s.openTabs = append(s.openTabs, newName)
	s.activeDocTab = newName
	return fmt.Sprintf("%s [NSDocumentController] Created & focused new tab %q (⌘N)", ts, newName)
}

func (s *SimulatedSandbox) closeActiveMacTabLocked(ts string) string {
	if len(s.openTabs) <= 1 {
		return fmt.Sprintf("%s [NSDocumentController] Retained primary document tab %q", ts, s.activeDocTab)
	}
	closed := s.openTabs[len(s.openTabs)-1]
	s.openTabs = s.openTabs[:len(s.openTabs)-1]
	s.activeDocTab = s.openTabs[len(s.openTabs)-1]
	return fmt.Sprintf("%s [NSDocumentController] Closed tab %q (⌘W) -> active %q", ts, closed, s.activeDocTab)
}

func (s *SimulatedSandbox) handleKeyComboLocked(ev protocol.HIDEvent, ts string) string {
	hasCmd := false
	for _, m := range ev.Modifiers {
		if strings.EqualFold(m, "cmd") || strings.EqualFold(m, "meta") {
			hasCmd = true
		}
	}
	k := strings.ToLower(ev.Key)

	if k == "escape" || k == "esc" {
		if s.contextMenu != nil && s.contextMenu.Visible {
			s.contextMenu.Visible = false
			return fmt.Sprintf("%s [CGEvent.Key] Escape dismissed open NSMenu", ts)
		}
		if s.activeScreen == "debug_sheet" {
			s.activeScreen = "app"
			return fmt.Sprintf("%s [UIKit.Key] Escape closed debug sheet", ts)
		}
		return fmt.Sprintf("%s [CGEvent.Key] Sent Escape keycode (53)", ts)
	}

	if k == "tab" {
		sections := []string{"canvas", "inspector", "metrics", "security"}
		if s.session.Platform == protocol.PlatformIOS {
			sections = []string{"overview", "analytics", "settings"}
		}
		for i, sec := range sections {
			if sec == s.activeSection {
				s.activeSection = sections[(i+1)%len(sections)]
				break
			}
		}
		return fmt.Sprintf("%s [FocusRing] Tab cycled active section -> %s", ts, s.activeSection)
	}

	if hasCmd {
		switch k {
		case "n":
			return s.openNewMacTabLocked(ts)
		case "w":
			return s.closeActiveMacTabLocked(ts)
		case "c":
			return fmt.Sprintf("%s [NSPasteboard] Copied %q to sandboxed clipboard (⌘C)", ts, s.inputText)
		case "v":
			s.inputText = s.inputText + " [已粘贴]"
			return fmt.Sprintf("%s [NSPasteboard] Pasted clipboard into focused editor (⌘V)", ts)
		}
	}

	return fmt.Sprintf("%s [CGEvent.Key] Key=%q Modifiers=%v injected", ts, ev.Key, ev.Modifiers)
}

func (s *SimulatedSandbox) handleSystemActionLocked(action, ts string) string {
	switch action {
	case "home":
		if s.activeScreen == "springboard" {
			s.activeScreen = "app"
		} else {
			s.activeScreen = "springboard"
		}
		return fmt.Sprintf("%s [idb.button] HOME pressed -> screen=%s", ts, s.activeScreen)
	case "rotate":
		if s.orientation == "portrait" {
			s.orientation = "landscape"
		} else {
			s.orientation = "portrait"
		}
		return fmt.Sprintf("%s [Simulator] Device orientation rotated -> %s", ts, s.orientation)
	case "shake":
		if s.activeScreen == "debug_sheet" {
			s.activeScreen = "app"
		} else {
			s.activeScreen = "debug_sheet"
		}
		return fmt.Sprintf("%s [Simulator] Shake gesture -> toggled Developer Menu (%s)", ts, s.activeScreen)
	case "focus_window":
		s.windowAutoFit = !s.windowAutoFit
		return fmt.Sprintf("%s [AXUIElement] Window Auto-Fit toggled -> %v", ts, s.windowAutoFit)
	}
	return ""
}

func hitRect(x, y float64, r protocol.Rect) bool {
	return x >= r.X && x <= r.X+r.W && y >= r.Y && y <= r.Y+r.H
}
