import Foundation

public enum BrowserStatus: String, Codable, Sendable {
    case idle = "IDLE"
    case agentActive = "AGENT_ACTIVE"
    case needsYou = "NEEDS_YOU"
    case userTakeover = "USER_TAKEOVER"
}

public enum ViewportMode: String, Codable, Sendable {
    case mobile
    case desktop
}

public struct ElementRect: Codable, Equatable, Sendable {
    public let x: Int
    public let y: Int
    public let width: Int
    public let height: Int
}

public struct FocusedInputMetadata: Codable, Equatable, Sendable {
    public let tagName: String
    public let inputType: String
    public let autocomplete: String?
    public let placeholder: String?
    public let rect: ElementRect
}

public struct BrowserSessionSummary: Codable, Identifiable, Equatable, Sendable {
    public var id: String { browserId }
    public let browserId: String
    public let accountId: String
    public let agentName: String
    public let machineName: String
    public let isHosted: Bool
    public var status: BrowserStatus
    public var takeoverReason: String?
    public var oneTimeFillPublicKey: String?
    public var currentUrl: String
    public var currentTitle: String
    public var canGoBack: Bool
    public var canGoForward: Bool
    public var viewportMode: ViewportMode
    public var viewportWidth: Int
    public var viewportHeight: Int
    public var useMyNetwork: Bool
    public var signedInDomains: [String]
    public var thumbnailDataUrl: String?
    public var focusedInput: FocusedInputMetadata?
    public var lastActiveAt: Int64
}

public struct WrappedAmkEnvelope: Codable, Equatable, Sendable {
    public let senderPublicKey: String
    public let sealedBox: String

    public init(senderPublicKey: String, sealedBox: String) {
        self.senderPublicKey = senderPublicKey
        self.sealedBox = sealedBox
    }
}

public struct OneTimeFillEnvelope: Codable, Equatable, Sendable {
    public let senderPublicKey: String
    public let targetPublicKey: String
    public let sealedBox: String

    public init(senderPublicKey: String, targetPublicKey: String, sealedBox: String) {
        self.senderPublicKey = senderPublicKey
        self.targetPublicKey = targetPublicKey
        self.sealedBox = sealedBox
    }
}

public struct FillCredentials: Codable, Equatable, Sendable {
    public var username: String
    public var password: String
    public var otp: String?
    public var autoSubmit: Bool
    public var timestamp: Int64

    public init(
        username: String,
        password: String,
        otp: String? = nil,
        autoSubmit: Bool = true,
        timestamp: Int64 = Int64(Date().timeIntervalSince1970 * 1000)
    ) {
        self.username = username
        self.password = password
        self.otp = otp
        self.autoSubmit = autoSubmit
        self.timestamp = timestamp
    }
}
