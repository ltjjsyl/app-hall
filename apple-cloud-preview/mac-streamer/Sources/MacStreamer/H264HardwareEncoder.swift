#if os(macOS)
import Foundation
import VideoToolbox
import CoreMedia
import CoreVideo

/// Ultra-low-latency Apple Silicon hardware H.264 encoder using VideoToolbox.
/// Configured with `RealTime = true`, `AllowFrameReordering = false` (Zero B-frames),
/// and Constrained Baseline/Main profile for universal iOS Safari & Android WebRTC hardware decoding.
public final class H264HardwareEncoder {
    public var onEncodedAnnexBFrame: ((Data, Bool, CMTime) -> Void)?

    private var session: VTCompressionSession?
    private let width: Int32
    private let height: Int32
    private let bitrateBps: Int

    public init(width: Int32, height: Int32, bitrateBps: Int = 4_000_000) throws {
        self.width = width
        self.height = height
        self.bitrateBps = bitrateBps
        try setupSession()
    }

    deinit {
        if let session {
            VTCompressionSessionInvalidate(session)
        }
    }

    private func setupSession() throws {
        let spec: [CFString: Any] = [
            kVTVideoEncoderSpecification_EnableLowLatencyRateControl: true,
            kVTVideoEncoderSpecification_RequireHardwareAcceleratedVideoEncoder: true
        ]

        var vtSession: VTCompressionSession?
        let status = VTCompressionSessionCreate(
            allocator: kCFAllocatorDefault,
            width: width,
            height: height,
            codecType: kCMVideoCodecType_H264,
            encoderSpecification: spec as CFDictionary,
            imageBufferAttributes: nil,
            compressedDataAllocator: nil,
            outputCallback: nil,
            refcon: nil,
            compressionSessionOut: &vtSession
        )
        guard status == noErr, let vtSession else {
            throw NSError(domain: "H264HardwareEncoder", code: Int(status),
                          userInfo: [NSLocalizedDescriptionKey: "Failed to create VTCompressionSession (\(status))"])
        }

        // Sub-5ms encoding tuning: RealTime ON, B-frames OFF, 1-second IDR GOP for fast mobile join
        VTSessionSetProperty(vtSession, key: kVTCompressionPropertyKey_RealTime, value: kCFBooleanTrue)
        VTSessionSetProperty(vtSession, key: kVTCompressionPropertyKey_AllowFrameReordering, value: kCFBooleanFalse)
        VTSessionSetProperty(vtSession, key: kVTCompressionPropertyKey_ProfileLevel, value: kVTProfileLevel_H264_Baseline_AutoLevel)
        VTSessionSetProperty(vtSession, key: kVTCompressionPropertyKey_AverageBitRate, value: bitrateBps as CFNumber)
        VTSessionSetProperty(vtSession, key: kVTCompressionPropertyKey_MaxKeyFrameInterval, value: 60 as CFNumber)
        VTSessionSetProperty(vtSession, key: kVTCompressionPropertyKey_MaxKeyFrameIntervalDuration, value: 1.0 as CFNumber)

        VTCompressionSessionPrepareToEncodeFrames(vtSession)
        self.session = vtSession
    }

    public func encode(sampleBuffer: CMSampleBuffer, forceKeyframe: Bool = false) {
        guard let session,
              let imageBuffer = CMSampleBufferGetImageBuffer(sampleBuffer) else {
            return
        }
        let pts = CMSampleBufferGetPresentationTimeStamp(sampleBuffer)
        var frameProps: CFDictionary?
        if forceKeyframe {
            frameProps = [kVTEncodeFrameOptionKey_ForceKeyFrame: kCFBooleanTrue] as CFDictionary
        }

        VTCompressionSessionEncodeFrame(
            session,
            imageBuffer: imageBuffer,
            presentationTimeStamp: pts,
            duration: .invalid,
            frameProperties: frameProps,
            infoFlagsOut: nil
        ) { [weak self] status, _, encodedBuffer in
            guard status == noErr, let encodedBuffer, let self else { return }
            self.handleEncodedBuffer(encodedBuffer, pts: pts)
        }
    }

    private func handleEncodedBuffer(_ sampleBuffer: CMSampleBuffer, pts: CMTime) {
        guard let attachments = CMSampleBufferGetSampleAttachmentsArray(sampleBuffer, createIfNecessary: false) as? [[CFString: Any]] else {
            return
        }
        let notSync = (attachments.first?[kCMSampleAttachmentKey_NotSync] as? Bool) ?? false
        let isKeyframe = !notSync

        var out = Data()
        let startCode = Data([0x00, 0x00, 0x00, 0x01])

        // Prepend SPS and PPS NAL units on keyframes for WebRTC / MSE instant decode
        if isKeyframe, let formatDesc = CMSampleBufferGetFormatDescription(sampleBuffer) {
            var spsPtr: UnsafePointer<UInt8>?
            var spsSize: Int = 0
            var ppsPtr: UnsafePointer<UInt8>?
            var ppsSize: Int = 0
            if CMVideoFormatDescriptionGetH264ParameterSetAtIndex(formatDesc, parameterSetIndex: 0, parameterSetPointerOut: &spsPtr, parameterSetSizeOut: &spsSize, parameterSetCountOut: nil, nalUnitHeaderLengthOut: nil) == noErr,
               let spsPtr {
                out.append(startCode)
                out.append(spsPtr, count: spsSize)
            }
            if CMVideoFormatDescriptionGetH264ParameterSetAtIndex(formatDesc, parameterSetIndex: 1, parameterSetPointerOut: &ppsPtr, parameterSetSizeOut: &ppsSize, parameterSetCountOut: nil, nalUnitHeaderLengthOut: nil) == noErr,
               let ppsPtr {
                out.append(startCode)
                out.append(ppsPtr, count: ppsSize)
            }
        }

        // Convert AVCC length-prefixed NALUs into Annex-B stream
        guard let dataBuffer = CMSampleBufferGetDataBuffer(sampleBuffer) else { return }
        var totalLen: Int = 0
        var rawPtr: UnsafeMutablePointer<Int8>?
        guard CMBlockBufferGetDataPointer(dataBuffer, atOffset: 0, lengthAtOffsetOut: nil, totalLengthOut: &totalLen, dataPointerOut: &rawPtr) == kCMBlockBufferNoErr,
              let rawPtr else { return }

        var offset = 0
        while offset + 4 <= totalLen {
            var naluLen: UInt32 = 0
            memcpy(&naluLen, rawPtr.advanced(by: offset), 4)
            naluLen = CFSwapInt32BigToHost(naluLen)
            offset += 4
            guard offset + Int(naluLen) <= totalLen else { break }
            out.append(startCode)
            rawPtr.advanced(by: offset).withMemoryRebound(to: UInt8.self, capacity: Int(naluLen)) { u8Ptr in
                out.append(u8Ptr, count: Int(naluLen))
            }
            offset += Int(naluLen)
        }

        onEncodedAnnexBFrame?(out, isKeyframe, pts)
    }
}
#endif
