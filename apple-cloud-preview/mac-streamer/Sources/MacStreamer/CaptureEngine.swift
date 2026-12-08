#if os(macOS)
import Foundation
import ScreenCaptureKit
import CoreMedia
import CoreVideo

/// Zero-copy GPU screen & per-process audio capture engine powered by macOS 13+ ScreenCaptureKit.
/// - For iOS Simulator: captures a specific `SCWindow` matching the Simulator UDID / window title
///   so multiple overlapping Simulator windows on a single Mac mini never occlude each other.
/// - For macOS Apps inside Tart VMs: captures either the full virtual display (`1280x800` HiDPI)
///   or the target application's window group with isolated audio.
public final class CaptureEngine: NSObject, SCStreamOutput, SCStreamDelegate {
    public struct Configuration {
        public var targetPID: pid_t?
        public var windowTitleSubstring: String?
        public var width: Int = 1280
        public var height: Int = 800
        public var fps: Int = 60
        public var captureAudio: Bool = true
        public init() {}
    }

    public var onVideoSampleBuffer: ((CMSampleBuffer) -> Void)?
    public var onAudioSampleBuffer: ((CMSampleBuffer) -> Void)?

    private let config: Configuration
    private var stream: SCStream?
    private let videoQueue = DispatchQueue(label: "com.apphall.streamer.video", qos: .userInteractive)
    private let audioQueue = DispatchQueue(label: "com.apphall.streamer.audio", qos: .userInteractive)

    public init(config: Configuration) {
        self.config = config
        super.init()
    }

    public func start() async throws {
        let content = try await SCShareableContent.excludingDesktopWindows(false, onScreenWindowsOnly: true)
        let filter: SCContentFilter

        if let titleMatch = config.windowTitleSubstring,
           let targetWindow = content.windows.first(where: { ($0.title ?? "").contains(titleMatch) }) {
            // Window-independent capture: unaffected by desktop overlapping windows!
            filter = SCContentFilter(desktopIndependentWindow: targetWindow)
        } else if let pid = config.targetPID,
                  let display = content.displays.first,
                  let targetApp = content.applications.first(where: { $0.processID == pid }) {
            filter = SCContentFilter(display: display, including: [targetApp], exceptingWindows: [])
        } else {
            guard let primaryDisplay = content.displays.first else {
                throw NSError(domain: "MacStreamer", code: -1, userInfo: [NSLocalizedDescriptionKey: "No active CGDisplay found"])
            }
            filter = SCContentFilter(display: primaryDisplay, excludingWindows: [])
        }

        let streamConfig = SCStreamConfiguration()
        streamConfig.width = config.width
        streamConfig.height = config.height
        streamConfig.minimumFrameInterval = CMTime(value: 1, timescale: CMTimeScale(config.fps))
        streamConfig.pixelFormat = kCVPixelFormatType_420YpCbCr8BiPlanarVideoRange
        streamConfig.queueDepth = 3
        streamConfig.showsCursor = false // Mobile viewer renders high-precision responsive virtual cursor

        if #available(macOS 13.0, *) {
            streamConfig.capturesAudio = config.captureAudio
            streamConfig.excludesCurrentProcessAudio = true
            streamConfig.sampleRate = 48000
            streamConfig.channelCount = 2
        }

        let scStream = SCStream(filter: filter, configuration: streamConfig, delegate: self)
        try scStream.addStreamOutput(self, type: .screen, sampleHandlerQueue: videoQueue)
        if config.captureAudio {
            try scStream.addStreamOutput(self, type: .audio, sampleHandlerQueue: audioQueue)
        }
        try await scStream.startCapture()
        self.stream = scStream
    }

    public func stop() async {
        try? await stream?.stopCapture()
        stream = nil
    }

    public func stream(_ stream: SCStream, didOutputSampleBuffer sampleBuffer: CMSampleBuffer, of type: SCStreamOutputType) {
        guard CMSampleBufferDataIsReady(sampleBuffer) else { return }
        switch type {
        case .screen:
            onVideoSampleBuffer?(sampleBuffer)
        case .audio:
            onAudioSampleBuffer?(sampleBuffer)
        @unknown default:
            break
        }
    }

    public func stream(_ stream: SCStream, didStopWithError error: Error) {
        fputs("[CaptureEngine] SCStream stopped with error: \(error.localizedDescription)\n", stderr)
    }
}
#endif
