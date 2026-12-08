import CryptoKit
import Foundation
import Observation

@Observable
@MainActor
public final class RelaySessionClient {
    public private(set) var browsers: [BrowserSessionSummary] = []
    public private(set) var latestFrameDataByBrowser: [String: Data] = [:]
    public private(set) var isConnected = false
    public private(set) var lastError: String?

    public let relayBaseURL: URL
    public let accountId: String

    private var webSocketTask: URLSessionWebSocketTask?
    private var exitNode: PhoneNetworkExitNode?

    public init(relayBaseURL: URL, accountId: String) {
        self.relayBaseURL = relayBaseURL
        self.accountId = accountId
        self.exitNode = PhoneNetworkExitNode { [weak self] jsonDict in
            Task { @MainActor in
                self?.sendRawDictionary(jsonDict)
            }
        }
    }

    public var needsYouBrowsers: [BrowserSessionSummary] {
        browsers.filter { $0.status == .needsYou }
    }

    public var activeBrowsers: [BrowserSessionSummary] {
        browsers.filter { $0.status != .needsYou }
    }

    public func connect() {
        guard webSocketTask == nil else { return }
        var components = URLComponents(url: relayBaseURL, resolvingAgainstBaseURL: false)!
        components.scheme = components.scheme == "https" ? "wss" : "ws"
        components.path = "/ws/controller"
        components.queryItems = [URLQueryItem(name: "accountId", value: accountId)]

        guard let wsURL = components.url else { return }
        let task = URLSession.shared.webSocketTask(with: wsURL)
        self.webSocketTask = task
        task.resume()
        self.isConnected = true
        listenNextMessage()
    }

    public func disconnectForBackground() {
        exitNode?.closeAllStreams()
        webSocketTask?.cancel(with: .goingAway, reason: nil)
        webSocketTask = nil
        isConnected = false
    }

    // MARK: - Pairing & Zero-Knowledge Key Transfer

    public func approveAgentPairing(pairingCode: String) async throws {
        let amk = try KeychainVault.shared.loadOrCreateAccountMasterKey()
        let code = pairingCode.trimmingCharacters(in: .whitespacesAndNewlines).uppercased()

        var lookupComp = URLComponents(url: relayBaseURL.appendingPathComponent("/api/pair/lookup"), resolvingAgainstBaseURL: false)!
        lookupComp.queryItems = [URLQueryItem(name: "code", value: code)]
        let (lookupData, lookupResp) = try await URLSession.shared.data(from: lookupComp.url!)
        guard (lookupResp as? HTTPURLResponse)?.statusCode == 200 else {
            throw URLError(.badServerResponse)
        }

        struct LookupInfo: Decodable {
            let daemonPublicKey: String
        }
        let info = try JSONDecoder().decode(LookupInfo.self, from: lookupData)
        let wrapped = try ZeroKnowledgeCrypto.wrapAmkForDaemon(
            amk: amk,
            daemonPublicKeyB64: info.daemonPublicKey,
            pairingCode: code
        )

        var req = URLRequest(url: relayBaseURL.appendingPathComponent("/api/pair/approve"))
        req.httpMethod = "POST"
        req.setValue("application/json", forHTTPHeaderField: "Content-Type")
        let body: [String: Any] = [
            "pairingCode": code,
            "accountId": accountId,
            "wrappedAmk": [
                "senderPublicKey": wrapped.senderPublicKey,
                "sealedBox": wrapped.sealedBox
            ]
        ]
        req.httpBody = try JSONSerialization.data(withJSONObject: body)
        let (_, approveResp) = try await URLSession.shared.data(for: req)
        guard (approveResp as? HTTPURLResponse)?.statusCode == 200 else {
            throw URLError(.cannotParseResponse)
        }
    }

    // MARK: - Browser Takeover Controls

    public func subscribeScreencast(browserId: String) {
        sendRawDictionary(["type": "screencast:subscribe", "browserId": browserId])
        sendRawDictionary(["type": "takeover:claim", "browserId": browserId])
    }

    public func unsubscribeScreencast(browserId: String) {
        sendRawDictionary(["type": "screencast:unsubscribe", "browserId": browserId])
    }

    public func handBackToAgent(browserId: String) {
        sendRawDictionary(["type": "takeover:hand_back", "browserId": browserId])
        sendRawDictionary(["type": "screencast:unsubscribe", "browserId": browserId])
    }

    public func sendTap(browserId: String, x: Int, y: Int) {
        sendRawDictionary([
            "type": "input:touch",
            "browserId": browserId,
            "action": "tap",
            "x": x,
            "y": y
        ])
    }

    public func sendScroll(browserId: String, x: Int, y: Int, deltaX: Int, deltaY: Int) {
        sendRawDictionary([
            "type": "input:touch",
            "browserId": browserId,
            "action": "scroll",
            "x": x,
            "y": y,
            "deltaX": deltaX,
            "deltaY": deltaY
        ])
    }

    public func sendCommittedText(browserId: String, text: String, submit: Bool = false) {
        sendRawDictionary([
            "type": "input:text",
            "browserId": browserId,
            "text": text,
            "submit": submit
        ])
    }

    public func sendSpecialKey(browserId: String, key: String) {
        sendRawDictionary([
            "type": "input:key",
            "browserId": browserId,
            "key": key
        ])
    }

    public func navigate(browserId: String, url: String) {
        sendRawDictionary([
            "type": "input:navigate",
            "browserId": browserId,
            "action": "goto",
            "url": url
        ])
    }

    public func setViewportMode(browserId: String, mode: ViewportMode) {
        sendRawDictionary([
            "type": "input:set_viewport",
            "browserId": browserId,
            "mode": mode.rawValue
        ])
    }

    public func setUseMyNetwork(browserId: String, enabled: Bool) {
        sendRawDictionary([
            "type": "network:set_use_my_network",
            "browserId": browserId,
            "enabled": enabled
        ])
    }

    public func fillCredentialsWithOneTimeKey(
        browser: BrowserSessionSummary,
        credentials: FillCredentials
    ) throws {
        guard let otkPub = browser.oneTimeFillPublicKey else {
            throw CloudWindowCryptoError.invalidKeyLength
        }
        let envelope = try ZeroKnowledgeCrypto.sealOneTimeFill(
            targetOneTimePublicKeyB64: otkPub,
            browserId: browser.browserId,
            credentials: credentials
        )
        sendRawDictionary([
            "type": "autofill:one_time_fill",
            "browserId": browser.browserId,
            "envelope": [
                "senderPublicKey": envelope.senderPublicKey,
                "targetPublicKey": envelope.targetPublicKey,
                "sealedBox": envelope.sealedBox
            ]
        ])
    }

    // MARK: - Internal WebSocket Loop

    private func sendRawDictionary(_ dict: [String: Any]) {
        guard let data = try? JSONSerialization.data(withJSONObject: dict),
              let text = String(data: data, encoding: .utf8) else { return }
        webSocketTask?.send(.string(text)) { _ in }
    }

    private func listenNextMessage() {
        webSocketTask?.receive { [weak self] result in
            Task { @MainActor in
                guard let self else { return }
                switch result {
                case .success(let message):
                    if case .string(let text) = message,
                       let data = text.data(using: .utf8) {
                        self.handleIncomingData(data)
                    }
                    self.listenNextMessage()
                case .failure(let err):
                    self.isConnected = false
                    self.lastError = err.localizedDescription
                    self.webSocketTask = nil
                }
            }
        }
    }

    private func handleIncomingData(_ data: Data) {
        guard let obj = try? JSONSerialization.jsonObject(with: data) as? [String: Any],
              let type = obj["type"] as? String else { return }

        switch type {
        case "browser:list":
            if let arr = obj["browsers"],
               let arrData = try? JSONSerialization.data(withJSONObject: arr),
               let decoded = try? JSONDecoder().decode([BrowserSessionSummary].self, from: arrData) {
                self.browsers = decoded
            }

        case "browser:state_update":
            if let bObj = obj["browser"],
               let bData = try? JSONSerialization.data(withJSONObject: bObj),
               let summary = try? JSONDecoder().decode(BrowserSessionSummary.self, from: bData) {
                if let idx = browsers.firstIndex(where: { $0.browserId == summary.browserId }) {
                    browsers[idx] = summary
                } else {
                    browsers.insert(summary, at: 0)
                }
            }

        case "browser:removed":
            if let bId = obj["browserId"] as? String {
                browsers.removeAll { $0.browserId == bId }
                latestFrameDataByBrowser.removeValue(forKey: bId)
            }

        case "screencast:frame":
            if let bId = obj["browserId"] as? String,
               let b64 = obj["dataB64"] as? String,
               let imgData = Data(base64Encoded: b64) {
                latestFrameDataByBrowser[bId] = imgData
            }

        case "tunnel:open":
            if let bId = obj["browserId"] as? String,
               let streamId = obj["streamId"] as? String,
               let host = obj["host"] as? String,
               let port = obj["port"] as? Int,
               let uPort = UInt16(exactly: port) {
                exitNode?.handleTunnelOpen(browserId: bId, streamId: streamId, host: host, port: uPort)
            }

        case "tunnel:data":
            if let direction = obj["direction"] as? String,
               direction == "to_phone",
               let streamId = obj["streamId"] as? String,
               let chunkB64 = obj["chunkB64"] as? String {
                exitNode?.handleTunnelDataToPhone(streamId: streamId, chunkBase64: chunkB64)
            }

        case "tunnel:close":
            if let streamId = obj["streamId"] as? String {
                exitNode?.handleTunnelCloseFromBrowser(streamId: streamId)
            }

        default:
            break
        }
    }
}
