import Foundation
import LocalAuthentication
import Security

public enum OneVaultConstants {
    public static let appGroupIdentifier = "group.com.onevault.shared"
    public static let keychainAccessGroup = "$(AppIdentifierPrefix)com.onevault.shared"
    public static let keychainService = "com.onevault.security"
    public static let cloudKitContainerIdentifier = "iCloud.com.onevault.sync"
    public static let biometricSlotId = "apple-secure-enclave-v1"

    /// Shared SQLite WAL database URL accessible by both Main App and AutoFill Extension.
    public static func sharedDatabaseURL() -> URL {
        if let groupURL = FileManager.default.containerURL(
            forSecurityApplicationGroupIdentifier: appGroupIdentifier
        ) {
            return groupURL.appendingPathComponent("onevault.sqlite", isDirectory: false)
        }
        let fallback = FileManager.default.urls(for: .applicationSupportDirectory, in: .userDomainMask)[0]
        try? FileManager.default.createDirectory(at: fallback, withIntermediateDirectories: true)
        return fallback.appendingPathComponent("onevault.sqlite", isDirectory: false)
    }
}

public enum KeychainServiceError: Error {
    case accessControlCreationFailed
    case unexpectedStatus(OSStatus)
    case dataCorrupted
}

/// Manages hardware-backed Keychain items shared between the macOS/iOS Main App and AutoFill Extension:
/// 1. Trusted-device `SecretKey` storage (so returning users only enter Master Password, matching 1Password UX).
/// 2. `.biometryCurrentSet` (Touch ID / Face ID) protected 32-byte `biometricKey` for <50ms, <12MB AutoFill unlock.
public final class BiometricKeychainService: Sendable {
    public static let shared = BiometricKeychainService()
    private init() {}

    // MARK: - Device Secret Key (Standard Keychain, ThisDeviceOnly)

    public func saveDeviceSecretKey(_ secretKey: String, accountEmail: String) throws {
        let data = Data(secretKey.utf8)
        let query: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: OneVaultConstants.keychainService,
            kSecAttrAccount as String: "secret-key:\(accountEmail)",
            kSecAttrAccessible as String: kSecAttrAccessibleWhenUnlockedThisDeviceOnly,
            kSecValueData as String: data
        ]
        SecItemDelete(query as CFDictionary)
        let status = SecItemAdd(query as CFDictionary, nil)
        guard status == errSecSuccess else {
            throw KeychainServiceError.unexpectedStatus(status)
        }
    }

    public func loadDeviceSecretKey(accountEmail: String) -> String? {
        let query: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: OneVaultConstants.keychainService,
            kSecAttrAccount as String: "secret-key:\(accountEmail)",
            kSecReturnData as String: true,
            kSecMatchLimit as String: kSecMatchLimitOne
        ]
        var item: CFTypeRef?
        let status = SecItemCopyMatching(query as CFDictionary, &item)
        guard status == errSecSuccess, let data = item as? Data else {
            return nil
        }
        return String(data: data, encoding: .utf8)
    }

    // MARK: - Biometric Wrapping Key (.biometryCurrentSet + Secure Enclave Policy)

    public func saveBiometricWrappingKey(_ keyData: Data, slotId: String = OneVaultConstants.biometricSlotId) throws {
        var error: Unmanaged<CFError>?
        guard let accessControl = SecAccessControlCreateWithFlags(
            nil,
            kSecAttrAccessibleWhenUnlockedThisDeviceOnly,
            [.biometryCurrentSet],
            &error
        ) else {
            throw KeychainServiceError.accessControlCreationFailed
        }

        deleteBiometricWrappingKey(slotId: slotId)

        let query: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: OneVaultConstants.keychainService,
            kSecAttrAccount as String: "biometric-slot:\(slotId)",
            kSecAttrAccessControl as String: accessControl,
            kSecValueData as String: keyData
        ]
        let status = SecItemAdd(query as CFDictionary, nil)
        guard status == errSecSuccess else {
            throw KeychainServiceError.unexpectedStatus(status)
        }
    }

    public func loadBiometricWrappingKey(
        localizedPrompt: String,
        slotId: String = OneVaultConstants.biometricSlotId
    ) throws -> Data {
        let context = LAContext()
        context.localizedReason = localizedPrompt

        let query: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: OneVaultConstants.keychainService,
            kSecAttrAccount as String: "biometric-slot:\(slotId)",
            kSecReturnData as String: true,
            kSecMatchLimit as String: kSecMatchLimitOne,
            kSecUseAuthenticationContext as String: context
        ]
        var item: CFTypeRef?
        let status = SecItemCopyMatching(query as CFDictionary, &item)
        guard status == errSecSuccess else {
            throw KeychainServiceError.unexpectedStatus(status)
        }
        guard let data = item as? Data, data.count == 32 else {
            throw KeychainServiceError.dataCorrupted
        }
        return data
    }

    public func deleteBiometricWrappingKey(slotId: String = OneVaultConstants.biometricSlotId) {
        let query: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: OneVaultConstants.keychainService,
            kSecAttrAccount as String: "biometric-slot:\(slotId)"
        ]
        SecItemDelete(query as CFDictionary)
    }
}
