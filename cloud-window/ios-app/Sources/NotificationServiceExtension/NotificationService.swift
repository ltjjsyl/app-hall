import CloudWindowKit
import Foundation
import UserNotifications

/// Decrypts E2EE browser page snapshots inside `time-sensitive` APNs push notifications
/// using the shared Keychain Access Group before rendering on the iPhone Lock Screen.
final class NotificationService: UNNotificationServiceExtension {
    private var contentHandler: ((UNNotificationContent) -> Void)?
    private var bestAttemptContent: UNMutableNotificationContent?

    override func didReceive(
        _ request: UNNotificationRequest,
        withContentHandler contentHandler: @escaping (UNNotificationContent) -> Void
    ) {
        self.contentHandler = contentHandler
        self.bestAttemptContent = (request.content.mutableCopy() as? UNMutableNotificationContent)

        guard let bestAttemptContent else {
            contentHandler(request.content)
            return
        }

        if let sealedThumbB64 = request.content.userInfo["sealedThumbnailB64"] as? String,
           let accountId = request.content.userInfo["accountId"] as? String,
           let version = request.content.userInfo["snapshotVersion"] as? UInt64,
           let amk = try? KeychainVault.shared.loadOrCreateAccountMasterKey(),
           let imageData = try? ZeroKnowledgeCrypto.openProfile(
               amk: amk,
               accountId: accountId,
               version: version,
               sealedBase64Url: sealedThumbB64
           ) {
            let tempURL = FileManager.default.temporaryDirectory
                .appendingPathComponent(UUID().uuidString)
                .appendingPathExtension("jpg")
            if (try? imageData.write(to: tempURL)) != nil,
               let attachment = try? UNNotificationAttachment(identifier: "snapshot", url: tempURL) {
                bestAttemptContent.attachments = [attachment]
            }
        }

        contentHandler(bestAttemptContent)
    }

    override func serviceExtensionTimeWillExpire() {
        if let contentHandler, let bestAttemptContent {
            contentHandler(bestAttemptContent)
        }
    }
}
