import AuthenticationServices
import Foundation

/// System AutoFill Credential Provider Extension (`macOS` & `iOS`).
///
/// Memory budget safety (< 48 MB iOS ceiling):
/// - Primary path uses `BiometricKeychainService` (`.biometryCurrentSet`) + `client.unlockWithBiometric(...)`
///   which skips Argon2id completely (< 5 ms, < 10 MB peak RAM).
/// - Fallback Master Password unlock uses `KdfParams::apple_cross_platform()` (19 MiB Argon2id).
/// - Immediately locks and wipes Rust memory (`client.lock()`) before returning the credential to the OS.
@available(macOS 14.0, iOS 17.0, *)
public final class CredentialProviderViewController: ASCredentialProviderViewController {
    private lazy var client: OneVaultClient? = {
        let dbPath = OneVaultConstants.sharedDatabaseURL().path
        return try? OneVaultClient.open(dbPath: dbPath)
    }()

    public private(set) var matchedCandidates: [FfiAutoFillCandidate] = []

    // MARK: - 1. QuickType Bar Direct Selection (Biometric Fast Path)

    public override func provideCredentialWithoutUserInteraction(
        for credentialIdentity: ASPasswordCredentialIdentity
    ) {
        // Never release secrets without biometric or user presence verification
        extensionContext.cancelRequest(
            withError: NSError(
                domain: ASExtensionErrorDomain,
                code: ASExtensionError.userInteractionRequired.rawValue
            )
        )
    }

    public override func prepareInterfaceToProvideCredential(
        for credentialIdentity: ASPasswordCredentialIdentity
    ) {
        guard let recordId = credentialIdentity.recordIdentifier,
              let vaultClient = client else {
            cancelWithFailedError()
            return
        }

        do {
            try unlockWithBiometrics(client: vaultClient)
            defer { try? vaultClient.lock() }

            let now = UInt64(Date().timeIntervalSince1970)
            let resolved = try vaultClient.resolveAutofillCredential(
                itemId: recordId,
                unixTimestampSecs: now
            )

            // 1Password UX parity: automatically place 6-digit TOTP on concealed expiring clipboard during AutoFill!
            if let totp = resolved.totpCode {
                Task { @MainActor in
                    SecureClipboardManager.shared.copyConcealed(totp, expireAfter: 45)
                }
            }

            let credential = ASPasswordCredential(user: resolved.username, password: resolved.password)
            extensionContext.completeRequest(withSelectedCredential: credential)
        } catch {
            cancelWithFailedError()
        }
    }

    // MARK: - 2. Full Extension Candidate Picker

    public override func prepareCredentialList(
        for serviceIdentifiers: [ASCredentialServiceIdentifier]
    ) {
        guard let vaultClient = client else {
            cancelWithFailedError()
            return
        }

        do {
            try unlockWithBiometrics(client: vaultClient)
            var targetURL: String?
            for identifier in serviceIdentifiers {
                switch identifier.type {
                case .URL:
                    targetURL = identifier.identifier
                case .domain:
                    if targetURL == nil {
                        targetURL = "https://\(identifier.identifier)"
                    }
                @unknown default:
                    break
                }
            }

            matchedCandidates = try vaultClient.autofillCandidates(
                targetUrl: targetURL,
                targetAppId: nil
            )
        } catch {
            // Leave matchedCandidates empty so the SwiftUI child view prompts for Master Password fallback
            matchedCandidates = []
        }
    }

    public func completeSelection(itemId: String) {
        guard let vaultClient = client else {
            cancelWithFailedError()
            return
        }
        defer { try? vaultClient.lock() }

        let now = UInt64(Date().timeIntervalSince1970)
        guard let resolved = try? vaultClient.resolveAutofillCredential(
            itemId: itemId,
            unixTimestampSecs: now
        ) else {
            cancelWithFailedError()
            return
        }

        if let totp = resolved.totpCode {
            Task { @MainActor in
                SecureClipboardManager.shared.copyConcealed(totp, expireAfter: 45)
            }
        }

        let credential = ASPasswordCredential(user: resolved.username, password: resolved.password)
        extensionContext.completeRequest(withSelectedCredential: credential)
    }

    private func unlockWithBiometrics(client: OneVaultClient) throws {
        if (try? client.isUnlocked()) == true { return }
        let bioKey = try BiometricKeychainService.shared.loadBiometricWrappingKey(
            localizedPrompt: "Authenticate to AutoFill with OneVault"
        )
        try client.unlockWithBiometric(
            slotId: OneVaultConstants.biometricSlotId,
            biometricKey: bioKey
        )
    }

    private func cancelWithFailedError() {
        try? client?.lock()
        extensionContext.cancelRequest(
            withError: NSError(
                domain: ASExtensionErrorDomain,
                code: ASExtensionError.failed.rawValue
            )
        )
    }
}
