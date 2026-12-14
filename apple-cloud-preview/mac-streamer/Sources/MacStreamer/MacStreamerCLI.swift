import Foundation

/// Entrypoint for `mac-streamer` daemon running on Apple Silicon hosts / Tart macOS guest VMs.
@main
struct MacStreamerCLI {
    static func main() async {
        let args = CommandLine.arguments
        var width = 1280
        var height = 800
        var fps = 60
        var windowTitle: String?
        var targetPID: Int32?

        var i = 1
        while i < args.count {
            switch args[i] {
            case "--help", "-h":
                print("Usage: mac-streamer [--width 1280] [--height 800] [--fps 60] [--window-title <title>] [--pid <pid>]")
                return
            case "--version":
                print("mac-streamer 0.2.0 (ScreenCaptureKit + VideoToolbox)")
                return
            case "--width" where i + 1 < args.count:
                width = Int(args[i + 1]) ?? 1280; i += 1
            case "--height" where i + 1 < args.count:
                height = Int(args[i + 1]) ?? 800; i += 1
            case "--fps" where i + 1 < args.count:
                fps = Int(args[i + 1]) ?? 60; i += 1
            case "--window-title" where i + 1 < args.count:
                windowTitle = args[i + 1]; i += 1
            case "--pid" where i + 1 < args.count:
                targetPID = Int32(args[i + 1]); i += 1
            default:
                break
            }
            i += 1
        }

        #if os(macOS)
        do {
            var capCfg = CaptureEngine.Configuration()
            capCfg.width = width
            capCfg.height = height
            capCfg.fps = fps
            capCfg.windowTitleSubstring = windowTitle
            capCfg.targetPID = targetPID

            let encoder = try H264HardwareEncoder(width: Int32(width), height: Int32(height))
            let capture = CaptureEngine(config: capCfg)
            _ = HIDInjector(displayWidth: CGFloat(width), displayHeight: CGFloat(height))

            var encodedFrames: UInt64 = 0
            encoder.onEncodedAnnexBFrame = { nalData, isKeyframe, _ in
                encodedFrames += 1
                if encodedFrames == 1 || encodedFrames % 300 == 0 {
                    print("[mac-streamer] encoded frame #\(encodedFrames) (\(nalData.count) bytes, keyframe=\(isKeyframe))")
                }
            }

            capture.onVideoSampleBuffer = { sampleBuffer in
                encoder.encode(sampleBuffer: sampleBuffer)
            }

            print("[mac-streamer] starting ScreenCaptureKit (\(width)x\(height) @ \(fps)fps) -> VideoToolbox H.264...")
            try await capture.start()
            try await Task.sleep(nanoseconds: .max)
        } catch {
            fputs("[mac-streamer] fatal error: \(error.localizedDescription)\n", stderr)
            exit(1)
        }
        #else
        print("[mac-streamer] native ScreenCaptureKit + VideoToolbox daemon requires macOS 13+ SDK (width=\(width), height=\(height), fps=\(fps), title=\(windowTitle ?? "display"), pid=\(targetPID ?? 0)).")
        #endif
    }
}
