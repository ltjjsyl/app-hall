import CryptoKit
import Foundation
import LocalAuthentication
import Security

public enum KeychainVaultError: Error {
    case accessControlCreationFailed
    case unhandledStatus(OSStatus)
    case invalidData
}

/// Manages hardware-protected keys in the iOS Keychain behind Face ID / Biometrics.
/// Shared across main app and NotificationServiceExtension via Keychain Access Group.
public final class KeychainVault: Sendable {
    public static let shared = KeychainVault()

    private let service = "com.cloudwindow.zero-knowledge"
    private let amkAccount = "account-master-key-v1"

    private init() {}

    /// Loads the 256-bit Account Master Key from Keychain, or generates and seals a new one on first launch.
    public func loadOrCreateAccountMasterKey(promptReason: String = "解锁云窗零知识主密钥") throws -> SymmetricKey {
        if let existing = try loadRawKey(account: amkAccount, promptReason: promptReason) {
            return SymmetricKey(data: existing)
        }
        let freshKey = ZeroKnowledgeCrypto.generateAccountMasterKey()
        let rawData = freshKey.withUnsafeBytes { Data($0) }
        try saveRawKey(rawData, account: amkAccount, requireBiometry: false)
        return freshKey
    }

    /// Saves a quick-fill site credential locally in the iPhone Keychain protected by `.biometryCurrentSet` (Face ID).
    /// Passwords are never uploaded to the CloudWindow server.
    public func saveQuickFillPassword(domain: String, username: String, password: String) throws {
        let accountKey = "cred:\(domain.lowercased()):\(username)"
        try saveRawKey(Data(password.utf8), account: accountKey, requireBiometry: true)
    }

    public func readQuickFillPassword(
        domain: String,
        username: String,
        promptReason: String = "使用 Face ID 自动填充密码"
    ) throws -> String? {
        let accountKey = "cred:\(domain.lowercased()):\(username)"
        guard let data = try loadRawKey(account: accountKey, promptReason: promptReason) else {
            return nil
        }
        return String(data: data, encoding: .utf8)
    }

    private func saveRawKey(_ data: Data, account: String, requireBiometry: Bool) throws {
        let deleteQuery: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: service,
            kSecAttrAccount as String: account
        ]
        SecItemDelete(deleteQuery as CFDictionary)

        var addQuery: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: service,
            kSecAttrAccount as String: account,
            kSecValueData as String: data
        ]

        if requireBiometry {
            var error: Unmanaged<CFError>?
            guard let access = SecAccessControlCreateWithFlags(
                nil,
                kSecAttrAccessibleWhenPasscodeSetThisDeviceOnly,
                .biometryCurrentSet,
                &error
            ) else {
                throw KeychainVaultError.accessControlCreationFailed
            }
            addQuery[kSecAttrAccessControl as String] = access
        } else {
            addQuery[kSecAttrAccessible as String] = kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly
        }

        let status = SecItemAdd(addQuery as CFDictionary, nil)
        guard status == errSecSuccess else {
            throw KeychainVaultError.unhandledStatus(status)
        }
    }

    private func loadRawKey(account: String, promptReason: String) throws -> Data? {
        let context = LAContext()
        context.localizedReason = promptReason

        let query: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: service,
            kSecAttrAccount as String: account,
            kSecReturnData as String: true,
            kSecMatchLimit as String: kSecMatchLimitOne,
            kSecUseAuthenticationContext as String: context
        ]

        var item: CFTypeRef?
        let status = SecItemCopyMatching(query as CFDictionary, &item)
        if status == errSecItemNotFound {
            return nil
        }
        guard status == errSecSuccess else {
            throw KeychainVaultError.unhandledStatus(status)
        }
        guard let data = item as? Data else {
            throw KeychainVaultError.invalidData
        }
        return data
    }
}
