#if os(macOS)
import Foundation
import CoreGraphics
import ApplicationServices

/// Injects reverse-control HID events received over WebRTC DataChannel into a macOS Tart VM
/// and tracks active `NSWindow` bounds via Accessibility API (`AXUIElement`) for mobile Window Auto-Fit.
public final class HIDInjector {
    private var cursorX: CGFloat
    private var cursorY: CGFloat
    private let displayWidth: CGFloat
    private let displayHeight: CGFloat

    public init(displayWidth: CGFloat = 1280, displayHeight: CGFloat = 800) {
        self.displayWidth = displayWidth
        self.displayHeight = displayHeight
        self.cursorX = displayWidth * 0.5
        self.cursorY = displayHeight * 0.5
    }

    /// Relative cursor move from mobile Virtual Trackpad — preserves macOS NSTrackingArea / SwiftUI `.onHover`.
    public func moveRelative(dxNorm: CGFloat, dyNorm: CGFloat) -> CGPoint {
        cursorX = min(max(0, cursorX + dxNorm * displayWidth), displayWidth - 1)
        cursorY = min(max(0, cursorY + dyNorm * displayHeight), displayHeight - 1)
        let pt = CGPoint(x: cursorX, y: cursorY)
        if let ev = CGEvent(mouseEventSource: nil, mouseType: .mouseMoved, mouseCursorPosition: pt, mouseButton: .left) {
            ev.post(tap: .cghidEventTap)
        }
        return CGPoint(x: cursorX / displayWidth, y: cursorY / displayHeight)
    }

    /// Absolute normalized click or right-click context menu trigger.
    public func click(xNorm: CGFloat?, yNorm: CGFloat?, rightButton: Bool) {
        if let xNorm, let yNorm {
            cursorX = min(max(0, xNorm * displayWidth), displayWidth - 1)
            cursorY = min(max(0, yNorm * displayHeight), displayHeight - 1)
        }
        let pt = CGPoint(x: cursorX, y: cursorY)
        let downType: CGEventType = rightButton ? .rightMouseDown : .leftMouseDown
        let upType: CGEventType = rightButton ? .rightMouseUp : .leftMouseUp
        let btn: CGMouseButton = rightButton ? .right : .left

        CGEvent(mouseEventSource: nil, mouseType: downType, mouseCursorPosition: pt, mouseButton: btn)?.post(tap: .cghidEventTap)
        CGEvent(mouseEventSource: nil, mouseType: upType, mouseCursorPosition: pt, mouseButton: btn)?.post(tap: .cghidEventTap)
    }

    /// Smooth pixel-level two-finger scroll wheel injection.
    public func scroll(dxNorm: CGFloat, dyNorm: CGFloat) {
        let pixelDY = Int32(dyNorm * 320.0)
        let pixelDX = Int32(dxNorm * 320.0)
        if let scrollEv = CGEvent(scrollWheelEvent2Source: nil, units: .pixel, wheelCount: 2, wheel1: pixelDY, wheel2: pixelDX, wheel3: 0) {
            scrollEv.post(tap: .cghidEventTap)
        }
    }

    /// Injects Mobile Native IME Unicode text directly into the focused macOS NSTextView / TextField.
    public func injectUnicodeText(_ text: String) {
        let utf16 = Array(text.utf16)
        guard !utf16.isEmpty else { return }
        if let down = CGEvent(keyboardEventSource: nil, virtualKey: 0, keyDown: true),
           let up = CGEvent(keyboardEventSource: nil, virtualKey: 0, keyDown: false) {
            down.keyboardSetUnicodeString(stringLength: utf16.count, unicodeString: utf16)
            up.keyboardSetUnicodeString(stringLength: utf16.count, unicodeString: utf16)
            down.post(tap: .cghidEventTap)
            up.post(tap: .cghidEventTap)
        }
    }

    /// Sends macOS shortcut combinations (e.g., ⌘N, ⌘W, ⌘C, ⌘V, Esc, Tab).
    public func sendKeyCombo(key: String, modifiers: [String]) {
        let keyCode = Self.virtualKeyCode(for: key)
        var flags: CGEventFlags = []
        for m in modifiers.map({ $0.lowercased() }) {
            switch m {
            case "cmd", "meta": flags.insert(.maskCommand)
            case "opt", "alt":  flags.insert(.maskAlternate)
            case "ctrl":        flags.insert(.maskControl)
            case "shift":       flags.insert(.maskShift)
            default: break
            }
        }
        if let down = CGEvent(keyboardEventSource: nil, virtualKey: keyCode, keyDown: true),
           let up = CGEvent(keyboardEventSource: nil, virtualKey: keyCode, keyDown: false) {
            down.flags = flags
            up.flags = flags
            down.post(tap: .cghidEventTap)
            up.post(tap: .cghidEventTap)
        }
    }

    /// Queries the focused window frame of a target PID via Accessibility API (`AXUIElement`)
    /// so the mobile phone viewer can auto-fit & crop onto the active window.
    public func queryFocusedWindowNormalizedBounds(pid: pid_t) -> CGRect? {
        let appElem = AXUIElementCreateApplication(pid)
        var focusedWin: CFTypeRef?
        guard AXUIElementCopyAttributeValue(appElem, kAXFocusedWindowAttribute as CFString, &focusedWin) == .success,
              let winRef = focusedWin else {
            return nil
        }
        let winElem = winRef as! AXUIElement
        var posRef: CFTypeRef?
        var sizeRef: CFTypeRef?
        guard AXUIElementCopyAttributeValue(winElem, kAXPositionAttribute as CFString, &posRef) == .success,
              AXUIElementCopyAttributeValue(winElem, kAXSizeAttribute as CFString, &sizeRef) == .success,
              let posVal = posRef, let sizeVal = sizeRef else {
            return nil
        }
        var pt = CGPoint.zero
        var sz = CGSize.zero
        AXValueGetValue(posVal as! AXValue, .cgPoint, &pt)
        AXValueGetValue(sizeVal as! AXValue, .cgSize, &sz)

        return CGRect(
            x: max(0, pt.x / displayWidth),
            y: max(0, pt.y / displayHeight),
            width: min(1, sz.width / displayWidth),
            height: min(1, sz.height / displayHeight)
        )
    }

    private static func virtualKeyCode(for key: String) -> CGKeyCode {
        switch key.lowercased() {
        case "a": return 0x00
        case "c": return 0x08
        case "v": return 0x09
        case "w": return 0x0D
        case "q": return 0x0C
        case "n": return 0x2D
        case "return", "enter": return 0x24
        case "tab": return 0x30
        case "escape", "esc": return 0x35
        default: return 0x31
        }
    }
}
#endif
