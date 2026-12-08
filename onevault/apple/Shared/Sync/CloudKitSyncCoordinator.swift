import CloudKit
import Foundation

/// Zero-knowledge CloudKit Private Database sync adapter built on iOS 17+ / macOS 14+ `CKSyncEngine`.
///
/// Security boundary: CloudKit acts strictly as an untrusted encrypted-blob transport.
/// Every `CKRecord` uploaded contains only AEAD ciphertexts (`AES-256-GCM`) and X25519-wrapped VaultKeys
/// exported by `OneVaultClient` (`vault-core`). Apple never receives `SecretKey`, `MasterPassword`, or plaintext.
@available(macOS 14.0, iOS 17.0, *)
public final class CloudKitSyncCoordinator: NSObject, CKSyncEngineDelegate, @unchecked Sendable {
    private let client: OneVaultClient
    private let zoneID = CKRecordZone.ID(zoneName: "OneVaultEncryptedZone", ownerName: CKCurrentUserDefaultName)
    private var syncEngine: CKSyncEngine?
    private let stateSerializationURL: URL
    private let onRemoteChangesMerged: (@Sendable () -> Void)?
    private let inFlightLock = NSLock()
    private var inFlightDeltaJson: String?

    public init(
        client: OneVaultClient,
        stateDirectoryURL: URL,
        onRemoteChangesMerged: (@Sendable () -> Void)? = nil
    ) {
        self.client = client
        self.stateSerializationURL = stateDirectoryURL.appendingPathComponent("cksync_state.bin")
        self.onRemoteChangesMerged = onRemoteChangesMerged
        super.init()

        let database = CKContainer(identifier: OneVaultConstants.cloudKitContainerIdentifier).privateCloudDatabase
        let savedState = Self.loadStateSerialization(from: stateSerializationURL)
        let config = CKSyncEngine.Configuration(
            database: database,
            stateSerialization: savedState,
            delegate: self
        )
        self.syncEngine = CKSyncEngine(config)
    }

    /// Enqueues all locally dirty encrypted vaults and items for push to CloudKit Private DB.
    public func enqueueLocalChanges() throws {
        guard let engine = syncEngine else { return }
        let deltaJson = try client.exportSyncDeltaJson()
        guard let data = deltaJson.data(using: .utf8),
              let raw = try JSONSerialization.jsonObject(with: data) as? [String: Any] else {
            return
        }

        var pendingIds: [CKSyncEngine.PendingRecordZoneChange] = []
        if let vaults = raw["vaults"] as? [[String: Any]] {
            for v in vaults {
                if let id = v["id"] as? String {
                    let recordID = CKRecord.ID(recordName: "vault:\(id)", zoneID: zoneID)
                    pendingIds.append(.saveRecord(recordID))
                }
            }
        }
        if let items = raw["items"] as? [[String: Any]] {
            for i in items {
                if let id = i["id"] as? String {
                    let recordID = CKRecord.ID(recordName: "item:\(id)", zoneID: zoneID)
                    pendingIds.append(.saveRecord(recordID))
                }
            }
        }

        if !pendingIds.isEmpty {
            engine.state.add(pendingDatabaseChanges: [.saveZone(CKRecordZone(zoneID: zoneID))])
            engine.state.add(pendingRecordZoneChanges: pendingIds)
        }
    }

    // MARK: - CKSyncEngineDelegate

    public func handleEvent(_ event: CKSyncEngine.Event, syncEngine: CKSyncEngine) async {
        switch event {
        case .stateUpdate(let update):
            Self.saveStateSerialization(update.stateSerialization, to: stateSerializationURL)

        case .fetchedRecordZoneChanges(let changes):
            await applyFetchedRecords(changes.modifications.map(\.record))

        case .sentRecordZoneChanges(let sent):
            // Clear local `dirty` flags ONLY after CloudKit confirmed every record in the batch.
            // On partial failure the rows stay dirty and are re-sent in the next batch.
            if sent.failedRecordSaves.isEmpty, let inFlight = takeInFlightDelta() {
                try? client.acknowledgeSyncPushedJson(deltaJson: inFlight)
            }

        default:
            break
        }
    }

    public func nextRecordZoneChangeBatch(
        _ context: CKSyncEngine.SendChangesContext,
        syncEngine: CKSyncEngine
    ) async -> CKSyncEngine.RecordZoneChangeBatch? {
        guard let deltaJson = try? client.exportSyncDeltaJson(),
              let data = deltaJson.data(using: .utf8),
              let raw = try? JSONSerialization.jsonObject(with: data) as? [String: Any] else {
            return nil
        }

        var recordsById: [CKRecord.ID: CKRecord] = [:]

        if let vaults = raw["vaults"] as? [[String: Any]] {
            for v in vaults {
                guard let id = v["id"] as? String,
                      let payloadData = try? JSONSerialization.data(withJSONObject: v),
                      let payloadStr = String(data: payloadData, encoding: .utf8) else { continue }
                let recID = CKRecord.ID(recordName: "vault:\(id)", zoneID: zoneID)
                let record = CKRecord(recordType: "EncryptedVault", recordID: recID)
                record["envelopeJson"] = payloadStr as CKRecordValue
                recordsById[recID] = record
            }
        }

        if let items = raw["items"] as? [[String: Any]] {
            for i in items {
                guard let id = i["id"] as? String,
                      let payloadData = try? JSONSerialization.data(withJSONObject: i),
                      let payloadStr = String(data: payloadData, encoding: .utf8) else { continue }
                let recID = CKRecord.ID(recordName: "item:\(id)", zoneID: zoneID)
                let record = CKRecord(recordType: "EncryptedItem", recordID: recID)
                record["envelopeJson"] = payloadStr as CKRecordValue
                recordsById[recID] = record
            }
        }

        let pending = syncEngine.state.pendingRecordZoneChanges.filter { context.options.scope.contains($0) }
        let batch = await CKSyncEngine.RecordZoneChangeBatch(pendingChanges: pending) { recordID in
            recordsById[recordID]
        }
        setInFlightDelta(deltaJson)
        return batch
    }

    private func setInFlightDelta(_ json: String) {
        inFlightLock.lock()
        inFlightDeltaJson = json
        inFlightLock.unlock()
    }

    private func takeInFlightDelta() -> String? {
        inFlightLock.lock()
        defer { inFlightLock.unlock() }
        let value = inFlightDeltaJson
        inFlightDeltaJson = nil
        return value
    }

    private func applyFetchedRecords(_ records: [CKRecord]) async {
        var vaults: [Any] = []
        var items: [Any] = []

        for record in records {
            guard let jsonStr = record["envelopeJson"] as? String,
                  let data = jsonStr.data(using: .utf8),
                  let obj = try? JSONSerialization.jsonObject(with: data) else { continue }
            if record.recordType == "EncryptedVault" {
                vaults.append(obj)
            } else if record.recordType == "EncryptedItem" {
                items.append(obj)
            }
        }

        guard !vaults.isEmpty || !items.isEmpty else { return }
        let bundleObj: [String: Any] = ["vaults": vaults, "items": items]
        if let data = try? JSONSerialization.data(withJSONObject: bundleObj),
           let deltaJson = String(data: data, encoding: .utf8) {
            _ = try? client.applySyncDeltaJson(deltaJson: deltaJson)
            onRemoteChangesMerged?()
        }
    }

    private static func loadStateSerialization(from url: URL) -> CKSyncEngine.State.Serialization? {
        guard let data = try? Data(contentsOf: url) else { return nil }
        return try? JSONDecoder().decode(CKSyncEngine.State.Serialization.self, from: data)
    }

    private static func saveStateSerialization(_ state: CKSyncEngine.State.Serialization, to url: URL) {
        guard let data = try? JSONEncoder().encode(state) else { return }
        try? data.write(to: url, options: .atomic)
    }
}
