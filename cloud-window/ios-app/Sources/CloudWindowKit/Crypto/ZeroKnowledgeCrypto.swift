import CryptoKit
import Foundation

public enum CloudWindowCryptoError: Error {
    case invalidBase64Url
    case invalidKeyLength
    case sealingFailed
    case openingFailed
}

/// Zero-Knowledge End-to-End Encryption using native Apple `CryptoKit`.
/// Byte-for-byte compatible with Rust `cloud-window-crypto-core` and TypeScript `@cloud-window/shared`.
///
/// AES-256-GCM combined layout: `nonce (12B) || ciphertext (NB) || tag (16B)` (native `AES.GCM.SealedBox.combined`).
public enum ZeroKnowledgeCrypto {
    public static let pairingWrapInfo = Data("cloud-window/v1/pairing-amk-wrap".utf8)
    public static let oneTimeFillInfo = Data("cloud-window/v1/one-time-password-fill".utf8)

    // MARK: - Base64URL (RFC 4648 Section 5, unpadded)

    public static func encodeBase64Url(_ data: Data) -> String {
        data.base64EncodedString()
            .replacingOccurrences(of: "+", with: "-")
            .replacingOccurrences(of: "/", with: "_")
            .replacingOccurrences(of: "=", with: "")
    }

    public static func decodeBase64Url(_ encoded: String) throws -> Data {
        var base64 = encoded.trimmingCharacters(in: .whitespacesAndNewlines)
            .replacingOccurrences(of: "-", with: "+")
            .replacingOccurrences(of: "_", with: "/")
        let remainder = base64.count % 4
        if remainder > 0 {
            base64.append(String(repeating: "=", count: 4 - remainder))
        }
        guard let data = Data(base64Encoded: base64) else {
            throw CloudWindowCryptoError.invalidBase64Url
        }
        return data
    }

    // MARK: - Account Master Key (AMK) Generation & Profile Encryption

    public static func generateAccountMasterKey() -> SymmetricKey {
        SymmetricKey(size: .bits256)
    }

    public static func profileAAD(accountId: String, version: UInt64) -> Data {
        Data("cloud-window:profile:v1:\(accountId):\(version)".utf8)
    }

    public static func sealProfile(
        amk: SymmetricKey,
        accountId: String,
        version: UInt64,
        plaintext: Data,
        explicitNonce: AES.GCM.Nonce? = nil
    ) throws -> String {
        let nonce = explicitNonce ?? AES.GCM.Nonce()
        let aad = profileAAD(accountId: accountId, version: version)
        let box = try AES.GCM.seal(plaintext, using: amk, nonce: nonce, authenticating: aad)
        guard let combined = box.combined else {
            throw CloudWindowCryptoError.sealingFailed
        }
        return encodeBase64Url(combined)
    }

    public static func openProfile(
        amk: SymmetricKey,
        accountId: String,
        version: UInt64,
        sealedBase64Url: String
    ) throws -> Data {
        let combined = try decodeBase64Url(sealedBase64Url)
        let box = try AES.GCM.SealedBox(combined: combined)
        let aad = profileAAD(accountId: accountId, version: version)
        return try AES.GCM.open(box, using: amk, authenticating: aad)
    }

    // MARK: - Pairing ECDH Key Wrapping (iPhone -> Agent Daemon)

    public static func wrapAmkForDaemon(
        amk: SymmetricKey,
        daemonPublicKeyB64: String,
        pairingCode: String
    ) throws -> WrappedAmkEnvelope {
        let daemonPubRaw = try decodeBase64Url(daemonPublicKeyB64)
        let daemonPubKey = try Curve25519.KeyAgreement.PublicKey(rawRepresentation: daemonPubRaw)

        let ephemeralPriv = Curve25519.KeyAgreement.PrivateKey()
        let ephemeralPubRaw = ephemeralPriv.publicKey.rawRepresentation

        let sharedSecret = try ephemeralPriv.sharedSecretFromKeyAgreement(with: daemonPubKey)
        let salt = Data(pairingCode.trimmingCharacters(in: .whitespacesAndNewlines).utf8)
        let wrapKey = sharedSecret.hkdfDerivedSymmetricKey(
            using: SHA256.self,
            salt: salt,
            sharedInfo: pairingWrapInfo,
            outputByteCount: 32
        )

        var aad = Data(capacity: 64)
        aad.append(daemonPubRaw)
        aad.append(ephemeralPubRaw)

        let amkBytes = amk.withUnsafeBytes { Data($0) }
        let sealed = try AES.GCM.seal(amkBytes, using: wrapKey, authenticating: aad)
        guard let combined = sealed.combined else {
            throw CloudWindowCryptoError.sealingFailed
        }

        return WrappedAmkEnvelope(
            senderPublicKey: encodeBase64Url(ephemeralPubRaw),
            sealedBox: encodeBase64Url(combined)
        )
    }

    // MARK: - One-Time Ephemeral Password Fill (iPhone Face ID -> Single Cloud Browser RAM)

    public static func sealOneTimeFill(
        targetOneTimePublicKeyB64: String,
        browserId: String,
        credentials: FillCredentials
    ) throws -> OneTimeFillEnvelope {
        let targetPubRaw = try decodeBase64Url(targetOneTimePublicKeyB64)
        let targetPubKey = try Curve25519.KeyAgreement.PublicKey(rawRepresentation: targetPubRaw)

        let ephemeralPriv = Curve25519.KeyAgreement.PrivateKey()
        let ephemeralPubRaw = ephemeralPriv.publicKey.rawRepresentation

        let sharedSecret = try ephemeralPriv.sharedSecretFromKeyAgreement(with: targetPubKey)
        let fillKey = sharedSecret.hkdfDerivedSymmetricKey(
            using: SHA256.self,
            salt: targetPubRaw,
            sharedInfo: oneTimeFillInfo,
            outputByteCount: 32
        )

        let jsonBytes = try JSONEncoder().encode(credentials)
        let aad = Data(browserId.utf8)
        let sealed = try AES.GCM.seal(jsonBytes, using: fillKey, authenticating: aad)
        guard let combined = sealed.combined else {
            throw CloudWindowCryptoError.sealingFailed
        }

        return OneTimeFillEnvelope(
            senderPublicKey: encodeBase64Url(ephemeralPubRaw),
            targetPublicKey: encodeBase64Url(targetPubRaw),
            sealedBox: encodeBase64Url(combined)
        )
    }
}
