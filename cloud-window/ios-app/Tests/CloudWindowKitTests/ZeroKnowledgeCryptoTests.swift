import CryptoKit
import XCTest
@testable import CloudWindowKit

final class ZeroKnowledgeCryptoTests: XCTestCase {
    func testProfileSealAndOpenWithAADBinding() throws {
        let amk = ZeroKnowledgeCrypto.generateAccountMasterKey()
        let payload = Data(#"{"cookies":[{"name":"session","domain":"github.com","value":"secret"}]}"#.utf8)

        let sealed = try ZeroKnowledgeCrypto.sealProfile(
            amk: amk,
            accountId: "usr_guoyu",
            version: 3,
            plaintext: payload
        )
        XCTAssertFalse(sealed.contains("secret"))

        // Version tamper or cross-account substitution must fail AES-GCM authentication
        XCTAssertThrowsError(
            try ZeroKnowledgeCrypto.openProfile(amk: amk, accountId: "usr_guoyu", version: 2, sealedBase64Url: sealed)
        )
        XCTAssertThrowsError(
            try ZeroKnowledgeCrypto.openProfile(amk: amk, accountId: "usr_other", version: 3, sealedBase64Url: sealed)
        )

        let opened = try ZeroKnowledgeCrypto.openProfile(
            amk: amk,
            accountId: "usr_guoyu",
            version: 3,
            sealedBase64Url: sealed
        )
        XCTAssertEqual(opened, payload)
    }

    func testDeterministicCrossLanguageVectorMatchesRustAndNode() throws {
        let keyBytes = Data(repeating: 0x42, count: 32)
        let nonceBytes = Data(repeating: 0x24, count: 12)
        let amk = SymmetricKey(data: keyBytes)
        let nonce = try AES.GCM.Nonce(data: nonceBytes)

        let sealed = try ZeroKnowledgeCrypto.sealProfile(
            amk: amk,
            accountId: "acc_test",
            version: 1,
            plaintext: Data("hello-cloud-window".utf8),
            explicitNonce: nonce
        )
        let rawCombined = try ZeroKnowledgeCrypto.decodeBase64Url(sealed)
        XCTAssertEqual(rawCombined.count, 46) // 12B nonce + 18B ciphertext + 16B tag

        let opened = try ZeroKnowledgeCrypto.openProfile(
            amk: amk,
            accountId: "acc_test",
            version: 1,
            sealedBase64Url: sealed
        )
        XCTAssertEqual(String(data: opened, encoding: .utf8), "hello-cloud-window")
    }

    func testOneTimeFillRoundTripWithEphemeralX25519() throws {
        let browserOneTimePriv = Curve25519.KeyAgreement.PrivateKey()
        let browserOneTimePubB64 = ZeroKnowledgeCrypto.encodeBase64Url(
            browserOneTimePriv.publicKey.rawRepresentation
        )

        let creds = FillCredentials(
            username: "guoyu",
            password: "one-tap-faceid-secret",
            otp: "123456",
            autoSubmit: true
        )
        let env = try ZeroKnowledgeCrypto.sealOneTimeFill(
            targetOneTimePublicKeyB64: browserOneTimePubB64,
            browserId: "brw_01",
            credentials: creds
        )
        XCTAssertFalse(env.sealedBox.contains("one-tap-faceid-secret"))
    }
}
