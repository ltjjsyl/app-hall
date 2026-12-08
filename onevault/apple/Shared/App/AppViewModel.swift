import Foundation
import Observation
import SwiftUI

@available(macOS 14.0, iOS 17.0, *)
@MainActor
@Observable
public final class AppViewModel {
    public enum VaultState {
        case uninitialized
        case locked(email: String)
        case onboardingEmergencyKit(bundle: FfiInitBundle)
        case unlocked
    }

    public private(set) var state: VaultState = .uninitialized
    public private(set) var vaults: [FfiVaultSummary] = []
    public var selectedVaultId: String? {
        didSet { refreshItems() }
    }
    public var selectedCategory: String? {
        didSet { refreshItems() }
    }
    public var searchQuery: String = "" {
        didSet { refreshItems() }
    }

    public private(set) var items: [FfiItemSummary] = []
    public var selectedItemId: String? {
        didSet { loadSelectedItemDetail() }
    }
    public private(set) var selectedItemDetail: FfiItemDetail?
    public private(set) var liveTotp: FfiTotpCode?
    public private(set) var watchtowerReport: FfiWatchtowerReport?
    public var errorMessage: String?
    public var statusToast: String?

    public let client: OneVaultClient
    private var syncCoordinator: CloudKitSyncCoordinator?
    private var totpTimerTask: Task<Void, Never>?

    public init() {
        let dbURL = OneVaultConstants.sharedDatabaseURL()
        // Fallback to in-memory only if sandbox container cannot open disk path
        self.client = (try? OneVaultClient.open(dbPath: dbURL.path))
            ?? (try! OneVaultClient.openInMemory())

        let stateDir = dbURL.deletingLastPathComponent()
        self.syncCoordinator = CloudKitSyncCoordinator(
            client: client,
            stateDirectoryURL: stateDir
        ) { [weak self] in
            Task { @MainActor in
                self?.reloadUnlockedData()
            }
        }
        refreshLockState()
    }

    public func refreshLockState() {
        do {
            if try !client.isInitialized() {
                state = .uninitialized
            } else if try client.isUnlocked() {
                state = .unlocked
                reloadUnlockedData()
            } else {
                let email = (try? client.accountEmail()) ?? ""
                state = .locked(email: email)
            }
        } catch {
            errorMessage = error.localizedDescription
        }
    }

    // MARK: - Onboarding & Authentication

    public func createAccount(email: String, masterPassword: String, enableBiometrics: Bool) {
        do {
            let bundle = try client.initializeAccount(email: email, masterPassword: masterPassword)
            try BiometricKeychainService.shared.saveDeviceSecretKey(bundle.secretKey, accountEmail: bundle.email)
            if enableBiometrics {
                enrollBiometrics()
            }
            try? syncCoordinator?.enqueueLocalChanges()
            state = .onboardingEmergencyKit(bundle: bundle)
        } catch {
            errorMessage = error.localizedDescription
        }
    }

    public func confirmEmergencyKitSaved() {
        state = .unlocked
        reloadUnlockedData()
    }

    public func unlockWithPassword(masterPassword: String, explicitSecretKey: String?) {
        do {
            let email = (try? client.accountEmail()) ?? ""
            let secretKey: String
            if let explicit = explicitSecretKey, !explicit.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                secretKey = explicit
            } else if let stored = BiometricKeychainService.shared.loadDeviceSecretKey(accountEmail: email) {
                secretKey = stored
            } else {
                errorMessage = "Secret Key is required on a new device."
                return
            }

            try client.unlock(masterPassword: masterPassword, secretKey: secretKey)
            try? BiometricKeychainService.shared.saveDeviceSecretKey(secretKey, accountEmail: email)
            state = .unlocked
            errorMessage = nil
            reloadUnlockedData()
        } catch {
            errorMessage = error.localizedDescription
        }
    }

    public func unlockWithBiometrics() {
        Task {
            do {
                let bioKey = try BiometricKeychainService.shared.loadBiometricWrappingKey(
                    localizedPrompt: "Unlock your OneVault encrypted vault"
                )
                try client.unlockWithBiometric(
                    slotId: OneVaultConstants.biometricSlotId,
                    biometricKey: bioKey
                )
                state = .unlocked
                errorMessage = nil
                reloadUnlockedData()
            } catch {
                errorMessage = "Biometric unlock unavailable; enter your Master Password."
            }
        }
    }

    public func enrollBiometrics() {
        do {
            let wrappingKey = try client.enrollBiometricUnlock(slotId: OneVaultConstants.biometricSlotId)
            try BiometricKeychainService.shared.saveBiometricWrappingKey(wrappingKey)
        } catch {
            errorMessage = "Could not enroll Touch ID / Face ID: \(error.localizedDescription)"
        }
    }

    public func lockVault() {
        totpTimerTask?.cancel()
        selectedItemDetail = nil
        liveTotp = nil
        items = []
        vaults = []
        try? client.lock()
        refreshLockState()
    }

    // MARK: - Vault & Item Operations

    public func reloadUnlockedData() {
        guard (try? client.isUnlocked()) == true else { return }
        vaults = (try? client.listVaults()) ?? []
        refreshItems()
    }

    public func refreshItems() {
        guard (try? client.isUnlocked()) == true else { return }
        let query = searchQuery.isEmpty ? nil : searchQuery
        items = (try? client.listItems(
            vaultId: selectedVaultId,
            category: selectedCategory,
            searchQuery: query,
            includeDeleted: false
        )) ?? []

        Task {
            await AutoFillIndexCoordinator.shared.rebuildIndex(
                from: items,
                privacyAllowQuickType: true
            )
        }
    }

    private func loadSelectedItemDetail() {
        totpTimerTask?.cancel()
        liveTotp = nil
        guard let itemId = selectedItemId else {
            selectedItemDetail = nil
            return
        }
        do {
            let detail = try client.getItemDetail(itemId: itemId)
            selectedItemDetail = detail
            if detail.summary.hasTotp {
                startTotpCountdown(for: itemId)
            }
        } catch {
            errorMessage = error.localizedDescription
        }
    }

    private func startTotpCountdown(for itemId: String) {
        totpTimerTask = Task {
            while !Task.isCancelled {
                let now = UInt64(Date().timeIntervalSince1970)
                if let code = try? client.getItemTotp(itemId: itemId, unixTimestampSecs: now) {
                    self.liveTotp = code
                }
                try? await Task.sleep(for: .seconds(1))
            }
        }
    }

    public func saveLoginItem(existingId: String?, input: FfiLoginItemInput) {
        do {
            let saved: FfiItemSummary
            if let existingId {
                saved = try client.updateLoginItem(itemId: existingId, input: input)
            } else {
                saved = try client.createLoginItem(input: input)
            }
            try? syncCoordinator?.enqueueLocalChanges()
            refreshItems()
            selectedItemId = saved.id
            loadSelectedItemDetail()
        } catch {
            errorMessage = error.localizedDescription
        }
    }

    public func deleteItem(id: String) {
        do {
            try client.softDeleteItem(itemId: id)
            try? syncCoordinator?.enqueueLocalChanges()
            if selectedItemId == id {
                selectedItemId = nil
            }
            refreshItems()
        } catch {
            errorMessage = error.localizedDescription
        }
    }

    public func copyConcealed(_ value: String, label: String) {
        SecureClipboardManager.shared.copyConcealed(value, expireAfter: 60)
        statusToast = "\(label) copied (auto-clears in 60s)"
    }

    public func runWatchtowerAudit() {
        let now = Int64(Date().timeIntervalSince1970)
        watchtowerReport = try? client.runWatchtower(nowUnixSecs: now)
    }

    public func import1PuxArchive(url: URL) {
        do {
            let stats = try client.import1pux(archivePath: url.path)
            try? syncCoordinator?.enqueueLocalChanges()
            reloadUnlockedData()
            statusToast = "Imported \(stats.itemsImported) items across \(stats.vaultsCreated) new vaults"
        } catch {
            errorMessage = error.localizedDescription
        }
    }
}
