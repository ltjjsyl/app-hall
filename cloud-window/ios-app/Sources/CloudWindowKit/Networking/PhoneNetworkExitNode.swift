import Foundation
import Network

/// Executes outbound TCP connections on the user's iPhone (5G Cellular / Home Wi-Fi) when "Use My Network" is active.
///
/// App Store Compliance Note (Guideline 2.5.4):
/// - Uses standard outbound `NWConnection` without requiring VPN `NEPacketTunnelProvider` entitlements.
/// - Operates strictly while the user has CloudWindow open in the foreground (plus ~30s `beginBackgroundTask` graceful drain),
///   never abusing silent audio, location, or VoIP background modes.
public final class PhoneNetworkExitNode: @unchecked Sendable {
    public typealias TunnelFrameSender = @Sendable ([String: Any]) -> Void

    private let queue = DispatchQueue(label: "com.cloudwindow.exit-node", qos: .userInitiated)
    private var connections: [String: NWConnection] = [:]
    private let sendRelayFrame: TunnelFrameSender

    public init(sendRelayFrame: @escaping TunnelFrameSender) {
        self.sendRelayFrame = sendRelayFrame
    }

    public func handleTunnelOpen(browserId: String, streamId: String, host: String, port: UInt16) {
        queue.async { [weak self] in
            guard let self else { return }
            guard let nwPort = NWEndpoint.Port(rawValue: port) else {
                self.sendOpened(browserId: browserId, streamId: streamId, ok: false, error: "Invalid port")
                return
            }

            let tcpOptions = NWProtocolTCP.Options()
            tcpOptions.noDelay = true
            let params = NWParameters(tls: nil, tcp: tcpOptions)

            // DNS resolution and TCP handshake occur directly on the iPhone's active network interface
            let conn = NWConnection(host: NWEndpoint.Host(host), port: nwPort, using: params)
            self.connections[streamId] = conn

            conn.stateUpdateHandler = { [weak self] state in
                guard let self else { return }
                switch state {
                case .ready:
                    self.sendOpened(browserId: browserId, streamId: streamId, ok: true, error: nil)
                    self.receiveLoop(browserId: browserId, streamId: streamId, connection: conn)
                case .failed(let err):
                    self.sendOpened(browserId: browserId, streamId: streamId, ok: false, error: err.localizedDescription)
                    self.cleanupStream(streamId: streamId)
                case .cancelled:
                    self.cleanupStream(streamId: streamId)
                default:
                    break
                }
            }

            conn.start(queue: self.queue)
        }
    }

    public func handleTunnelDataToPhone(streamId: String, chunkBase64: String) {
        guard let data = Data(base64Encoded: chunkBase64) else { return }
        queue.async { [weak self] in
            guard let conn = self?.connections[streamId] else { return }
            conn.send(content: data, completion: .contentProcessed { [weak self] error in
                if error != nil {
                    self?.closeStreamAndNotify(streamId: streamId, browserId: nil)
                }
            })
        }
    }

    public func handleTunnelCloseFromBrowser(streamId: String) {
        queue.async { [weak self] in
            self?.cleanupStream(streamId: streamId)
        }
    }

    /// Gracefully drains all active proxied TCP streams when the iOS app transitions to background suspension.
    public func closeAllStreams() {
        queue.async { [weak self] in
            guard let self else { return }
            for (_, conn) in self.connections {
                conn.cancel()
            }
            self.connections.removeAll()
        }
    }

    private func receiveLoop(browserId: String, streamId: String, connection: NWConnection) {
        connection.receive(minimumIncompleteLength: 1, maximumLength: 32 * 1024) { [weak self] data, _, isComplete, error in
            guard let self else { return }
            if let data, !data.isEmpty {
                self.sendRelayFrame([
                    "type": "tunnel:data",
                    "browserId": browserId,
                    "streamId": streamId,
                    "direction": "to_browser",
                    "chunkB64": data.base64EncodedString()
                ])
            }
            if isComplete || error != nil {
                self.closeStreamAndNotify(streamId: streamId, browserId: browserId)
            } else {
                self.receiveLoop(browserId: browserId, streamId: streamId, connection: connection)
            }
        }
    }

    private func sendOpened(browserId: String, streamId: String, ok: Bool, error: String?) {
        var payload: [String: Any] = [
            "type": "tunnel:opened",
            "browserId": browserId,
            "streamId": streamId,
            "ok": ok
        ]
        if let error {
            payload["error"] = error
        }
        sendRelayFrame(payload)
    }

    private func closeStreamAndNotify(streamId: String, browserId: String?) {
        cleanupStream(streamId: streamId)
        if let browserId {
            sendRelayFrame([
                "type": "tunnel:close",
                "browserId": browserId,
                "streamId": streamId
            ])
        }
    }

    private func cleanupStream(streamId: String) {
        if let conn = connections.removeValue(forKey: streamId) {
            conn.cancel()
        }
    }
}
