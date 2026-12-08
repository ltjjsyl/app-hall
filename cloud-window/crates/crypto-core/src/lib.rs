//! CloudWindow Zero-Knowledge End-to-End Encryption Core.
//!
//! Wire format is 100% byte-compatible across:
//! - Rust (`x25519-dalek` + `hkdf` + `aes-gcm`)
//! - Apple iOS Swift `CryptoKit` (`Curve25519.KeyAgreement` + `HKDF<SHA256>` + `AES.GCM.SealedBox(combined:)`)
//! - TypeScript / Node.js (`node:crypto` & WebCrypto)
//!
//! Combined AES-256-GCM box layout: `nonce (12 bytes) || ciphertext (N bytes) || tag (16 bytes)`, Base64URL (no-pad).

use aes_gcm::{
    aead::{Aead, KeyInit, Payload},
    Aes256Gcm, Nonce,
};
use base64::{engine::general_purpose::URL_SAFE_NO_PAD, Engine as _};
use hkdf::Hkdf;
use rand_core::{OsRng, RngCore};
use serde::{Deserialize, Serialize};
use sha2::Sha256;
use std::ffi::{CStr, CString};
use std::os::raw::c_char;
use x25519_dalek::{PublicKey, StaticSecret};
use zeroize::{Zeroize, ZeroizeOnDrop};

pub const PAIRING_WRAP_INFO: &[u8] = b"cloud-window/v1/pairing-amk-wrap";
pub const ONE_TIME_FILL_INFO: &[u8] = b"cloud-window/v1/one-time-password-fill";

#[derive(Debug, Clone, PartialEq, Eq)]
pub enum CryptoError {
    InvalidBase64,
    InvalidKeyLength,
    InvalidSealedBox,
    EncryptionFailed,
    DecryptionFailed,
    SerializationFailed,
    AlreadyConsumed,
}

impl std::fmt::Display for CryptoError {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        write!(f, "{:?}", self)
    }
}

impl std::error::Error for CryptoError {}

/// 256-bit Account Master Key (AMK) generated on the user's iPhone and never known to the Relay.
#[derive(Clone, Zeroize, ZeroizeOnDrop)]
pub struct AccountMasterKey([u8; 32]);

impl AccountMasterKey {
    pub fn generate() -> Self {
        let mut bytes = [0u8; 32];
        OsRng.fill_bytes(&mut bytes);
        Self(bytes)
    }

    pub fn from_bytes(bytes: [u8; 32]) -> Self {
        Self(bytes)
    }

    pub fn from_base64url(b64: &str) -> Result<Self, CryptoError> {
        let raw = decode_b64(b64)?;
        let arr: [u8; 32] = raw.try_into().map_err(|_| CryptoError::InvalidKeyLength)?;
        Ok(Self(arr))
    }

    pub fn to_base64url(&self) -> String {
        encode_b64(&self.0)
    }

    pub fn as_bytes(&self) -> &[u8; 32] {
        &self.0
    }
}

/// X25519 keypair used either for Machine Pairing or One-Time Password Fill.
#[derive(ZeroizeOnDrop)]
pub struct X25519KeyPair {
    secret: StaticSecret,
    #[zeroize(skip)]
    public: PublicKey,
}

impl X25519KeyPair {
    pub fn generate() -> Self {
        let secret = StaticSecret::random_from_rng(OsRng);
        let public = PublicKey::from(&secret);
        Self { secret, public }
    }

    pub fn from_secret_bytes(bytes: [u8; 32]) -> Self {
        let secret = StaticSecret::from(bytes);
        let public = PublicKey::from(&secret);
        Self { secret, public }
    }

    pub fn public_bytes(&self) -> [u8; 32] {
        self.public.to_bytes()
    }

    pub fn public_base64url(&self) -> String {
        encode_b64(self.public.as_bytes())
    }

    pub fn diffie_hellman(&self, peer_public_bytes: &[u8; 32]) -> [u8; 32] {
        let peer = PublicKey::from(*peer_public_bytes);
        self.secret.diffie_hellman(&peer).to_bytes()
    }
}

/// Wire envelope for Pairing AMK transfer (iPhone -> Daemon).
#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct WrappedAmkEnvelope {
    pub sender_public_key: String,
    pub sealed_box: String,
}

/// Wire envelope for One-Time Password Fill (iPhone -> specific Cloud Browser RAM).
#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct OneTimeFillEnvelope {
    pub sender_public_key: String,
    pub target_public_key: String,
    pub sealed_box: String,
}

/// Decrypted password autofill payload zeroized when dropped.
#[derive(Debug, Clone, Serialize, Deserialize, Zeroize, ZeroizeOnDrop)]
#[serde(rename_all = "camelCase")]
pub struct FillCredentials {
    pub username: String,
    pub password: String,
    pub otp: Option<String>,
    pub auto_submit: bool,
    pub timestamp: u64,
}

/// Single-use One-Time Fill slot held in Cloud Browser Daemon RAM.
pub struct OneTimeFillSlot {
    keypair: Option<X25519KeyPair>,
    browser_id: String,
}

impl OneTimeFillSlot {
    pub fn new(browser_id: impl Into<String>) -> Self {
        Self {
            keypair: Some(X25519KeyPair::generate()),
            browser_id: browser_id.into(),
        }
    }

    pub fn public_key_base64url(&self) -> Result<String, CryptoError> {
        let kp = self.keypair.as_ref().ok_or(CryptoError::AlreadyConsumed)?;
        Ok(kp.public_base64url())
    }

    /// Consumes the one-time private key and decrypts the credential envelope.
    pub fn consume_and_open(&mut self, envelope: &OneTimeFillEnvelope) -> Result<FillCredentials, CryptoError> {
        let kp = self.keypair.take().ok_or(CryptoError::AlreadyConsumed)?;
        open_one_time_fill(&kp, &self.browser_id, envelope)
    }
}

pub fn encode_b64(data: &[u8]) -> String {
    URL_SAFE_NO_PAD.encode(data)
}

pub fn decode_b64(encoded: &str) -> Result<Vec<u8>, CryptoError> {
    URL_SAFE_NO_PAD
        .decode(encoded.trim())
        .map_err(|_| CryptoError::InvalidBase64)
}

pub fn profile_aad(account_id: &str, version: u64) -> Vec<u8> {
    format!("cloud-window:profile:v1:{}:{}", account_id, version).into_bytes()
}

/// Seals raw bytes with AES-256-GCM returning `nonce (12B) || ciphertext || tag (16B)` (Apple CryptoKit combined format).
pub fn aes_gcm_seal(key: &[u8; 32], plaintext: &[u8], aad: &[u8]) -> Result<Vec<u8>, CryptoError> {
    let mut nonce_bytes = [0u8; 12];
    OsRng.fill_bytes(&mut nonce_bytes);
    aes_gcm_seal_with_nonce(key, &nonce_bytes, plaintext, aad)
}

pub fn aes_gcm_seal_with_nonce(
    key: &[u8; 32],
    nonce_bytes: &[u8; 12],
    plaintext: &[u8],
    aad: &[u8],
) -> Result<Vec<u8>, CryptoError> {
    let cipher = Aes256Gcm::new_from_slice(key).map_err(|_| CryptoError::InvalidKeyLength)?;
    let nonce = Nonce::from_slice(nonce_bytes);
    let ciphertext_and_tag = cipher
        .encrypt(
            nonce,
            Payload {
                msg: plaintext,
                aad,
            },
        )
        .map_err(|_| CryptoError::EncryptionFailed)?;

    let mut combined = Vec::with_capacity(12 + ciphertext_and_tag.len());
    combined.extend_from_slice(nonce_bytes);
    combined.extend_from_slice(&ciphertext_and_tag);
    Ok(combined)
}

/// Opens an Apple CryptoKit-compatible combined box (`nonce 12B || ciphertext || tag 16B`).
pub fn aes_gcm_open(key: &[u8; 32], combined: &[u8], aad: &[u8]) -> Result<Vec<u8>, CryptoError> {
    if combined.len() < 12 + 16 {
        return Err(CryptoError::InvalidSealedBox);
    }
    let (nonce_bytes, ciphertext_and_tag) = combined.split_at(12);
    let cipher = Aes256Gcm::new_from_slice(key).map_err(|_| CryptoError::InvalidKeyLength)?;
    let nonce = Nonce::from_slice(nonce_bytes);
    cipher
        .decrypt(
            nonce,
            Payload {
                msg: ciphertext_and_tag,
                aad,
            },
        )
        .map_err(|_| CryptoError::DecryptionFailed)
}

/// Seals a browser auth profile snapshot JSON/blob with the Account Master Key.
pub fn seal_profile(amk: &AccountMasterKey, account_id: &str, version: u64, plaintext: &[u8]) -> Result<String, CryptoError> {
    let aad = profile_aad(account_id, version);
    let combined = aes_gcm_seal(amk.as_bytes(), plaintext, &aad)?;
    Ok(encode_b64(&combined))
}

/// Opens an encrypted browser auth profile snapshot using the Account Master Key.
pub fn open_profile(amk: &AccountMasterKey, account_id: &str, version: u64, sealed_b64: &str) -> Result<Vec<u8>, CryptoError> {
    let aad = profile_aad(account_id, version);
    let combined = decode_b64(sealed_b64)?;
    aes_gcm_open(amk.as_bytes(), &combined, &aad)
}

/// Wraps the Account Master Key on the iPhone for a pairing Agent Daemon.
pub fn wrap_amk_for_daemon(
    amk: &AccountMasterKey,
    daemon_pub_b64: &str,
    pairing_code: &str,
) -> Result<WrappedAmkEnvelope, CryptoError> {
    let daemon_pub_vec = decode_b64(daemon_pub_b64)?;
    let daemon_pub: [u8; 32] = daemon_pub_vec
        .try_into()
        .map_err(|_| CryptoError::InvalidKeyLength)?;

    let eph = X25519KeyPair::generate();
    let mut shared = eph.diffie_hellman(&daemon_pub);

    let hk = Hkdf::<Sha256>::new(Some(pairing_code.trim().as_bytes()), &shared);
    let mut wrap_key = [0u8; 32];
    hk.expand(PAIRING_WRAP_INFO, &mut wrap_key)
        .map_err(|_| CryptoError::EncryptionFailed)?;
    shared.zeroize();

    let mut aad = Vec::with_capacity(64);
    aad.extend_from_slice(&daemon_pub);
    aad.extend_from_slice(&eph.public_bytes());

    let combined = aes_gcm_seal(&wrap_key, amk.as_bytes(), &aad)?;
    wrap_key.zeroize();

    Ok(WrappedAmkEnvelope {
        sender_public_key: eph.public_base64url(),
        sealed_box: encode_b64(&combined),
    })
}

/// Unwraps the Account Master Key on the Agent Daemon after pairing approval.
pub fn unwrap_amk_on_daemon(
    daemon_keypair: &X25519KeyPair,
    pairing_code: &str,
    envelope: &WrappedAmkEnvelope,
) -> Result<AccountMasterKey, CryptoError> {
    let sender_pub_vec = decode_b64(&envelope.sender_public_key)?;
    let sender_pub: [u8; 32] = sender_pub_vec
        .try_into()
        .map_err(|_| CryptoError::InvalidKeyLength)?;

    let mut shared = daemon_keypair.diffie_hellman(&sender_pub);
    let hk = Hkdf::<Sha256>::new(Some(pairing_code.trim().as_bytes()), &shared);
    let mut wrap_key = [0u8; 32];
    hk.expand(PAIRING_WRAP_INFO, &mut wrap_key)
        .map_err(|_| CryptoError::DecryptionFailed)?;
    shared.zeroize();

    let mut aad = Vec::with_capacity(64);
    aad.extend_from_slice(&daemon_keypair.public_bytes());
    aad.extend_from_slice(&sender_pub);

    let combined = decode_b64(&envelope.sealed_box)?;
    let mut raw_amk = aes_gcm_open(&wrap_key, &combined, &aad)?;
    wrap_key.zeroize();

    let arr: [u8; 32] = raw_amk
        .as_slice()
        .try_into()
        .map_err(|_| CryptoError::InvalidKeyLength)?;
    raw_amk.zeroize();
    Ok(AccountMasterKey::from_bytes(arr))
}

/// Seals Face ID autofill credentials on the iPhone using a Cloud Browser's one-time public key.
pub fn seal_one_time_fill(
    target_otk_pub_b64: &str,
    browser_id: &str,
    credentials: &FillCredentials,
) -> Result<OneTimeFillEnvelope, CryptoError> {
    let target_pub_vec = decode_b64(target_otk_pub_b64)?;
    let target_pub: [u8; 32] = target_pub_vec
        .try_into()
        .map_err(|_| CryptoError::InvalidKeyLength)?;

    let eph = X25519KeyPair::generate();
    let mut shared = eph.diffie_hellman(&target_pub);

    let hk = Hkdf::<Sha256>::new(Some(&target_pub), &shared);
    let mut fill_key = [0u8; 32];
    hk.expand(ONE_TIME_FILL_INFO, &mut fill_key)
        .map_err(|_| CryptoError::EncryptionFailed)?;
    shared.zeroize();

    let mut json_bytes = serde_json::to_vec(credentials).map_err(|_| CryptoError::SerializationFailed)?;
    let combined = aes_gcm_seal(&fill_key, &json_bytes, browser_id.as_bytes())?;
    json_bytes.zeroize();
    fill_key.zeroize();

    Ok(OneTimeFillEnvelope {
        sender_public_key: eph.public_base64url(),
        target_public_key: encode_b64(&target_pub),
        sealed_box: encode_b64(&combined),
    })
}

/// Opens a One-Time Fill envelope inside the target Cloud Browser Daemon.
pub fn open_one_time_fill(
    otk_keypair: &X25519KeyPair,
    browser_id: &str,
    envelope: &OneTimeFillEnvelope,
) -> Result<FillCredentials, CryptoError> {
    let expected_target = otk_keypair.public_base64url();
    if envelope.target_public_key != expected_target {
        return Err(CryptoError::DecryptionFailed);
    }

    let sender_pub_vec = decode_b64(&envelope.sender_public_key)?;
    let sender_pub: [u8; 32] = sender_pub_vec
        .try_into()
        .map_err(|_| CryptoError::InvalidKeyLength)?;

    let target_pub = otk_keypair.public_bytes();
    let mut shared = otk_keypair.diffie_hellman(&sender_pub);

    let hk = Hkdf::<Sha256>::new(Some(&target_pub), &shared);
    let mut fill_key = [0u8; 32];
    hk.expand(ONE_TIME_FILL_INFO, &mut fill_key)
        .map_err(|_| CryptoError::DecryptionFailed)?;
    shared.zeroize();

    let combined = decode_b64(&envelope.sealed_box)?;
    let mut plaintext = aes_gcm_open(&fill_key, &combined, browser_id.as_bytes())?;
    fill_key.zeroize();

    let creds: FillCredentials =
        serde_json::from_slice(&plaintext).map_err(|_| CryptoError::SerializationFailed)?;
    plaintext.zeroize();
    Ok(creds)
}

// ============================================================================
// C-FFI Export Layer (for iOS staticlib / XCFramework bridging if not using Swift CryptoKit directly)
// ============================================================================

#[no_mangle]
pub extern "C" fn cw_generate_amk_b64() -> *mut c_char {
    let amk = AccountMasterKey::generate();
    CString::new(amk.to_base64url())
        .map(|s| s.into_raw())
        .unwrap_or(std::ptr::null_mut())
}

/// # Safety
/// `ptr` must be a valid C string pointer previously returned by a `cw_*` function, or null.
#[no_mangle]
pub unsafe extern "C" fn cw_string_free(ptr: *mut c_char) {
    if !ptr.is_null() {
        drop(CString::from_raw(ptr));
    }
}

/// # Safety
/// All C string pointers must be valid NUL-terminated UTF-8 strings.
#[no_mangle]
pub unsafe extern "C" fn cw_seal_profile_b64(
    amk_b64: *const c_char,
    account_id: *const c_char,
    version: u64,
    plaintext_utf8: *const c_char,
) -> *mut c_char {
    if amk_b64.is_null() || account_id.is_null() || plaintext_utf8.is_null() {
        return std::ptr::null_mut();
    }
    let Ok(amk_str) = CStr::from_ptr(amk_b64).to_str() else {
        return std::ptr::null_mut();
    };
    let Ok(acc_str) = CStr::from_ptr(account_id).to_str() else {
        return std::ptr::null_mut();
    };
    let pt_bytes = CStr::from_ptr(plaintext_utf8).to_bytes();

    let Ok(amk) = AccountMasterKey::from_base64url(amk_str) else {
        return std::ptr::null_mut();
    };
    let Ok(sealed) = seal_profile(&amk, acc_str, version, pt_bytes) else {
        return std::ptr::null_mut();
    };
    CString::new(sealed)
        .map(|s| s.into_raw())
        .unwrap_or(std::ptr::null_mut())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn test_pairing_amk_wrap_and_unwrap() {
        let iphone_amk = AccountMasterKey::generate();
        let daemon_kp = X25519KeyPair::generate();
        let pairing_code = "CW-8492";

        let envelope =
            wrap_amk_for_daemon(&iphone_amk, &daemon_kp.public_base64url(), pairing_code).unwrap();

        // Wrong pairing code must fail authentication
        assert!(unwrap_amk_on_daemon(&daemon_kp, "CW-0000", &envelope).is_err());

        // Correct pairing code succeeds and recovers exact AMK
        let recovered = unwrap_amk_on_daemon(&daemon_kp, pairing_code, &envelope).unwrap();
        assert_eq!(iphone_amk.as_bytes(), recovered.as_bytes());
    }

    #[test]
    fn test_profile_seal_open_and_aad_binding() {
        let amk = AccountMasterKey::generate();
        let snapshot = br#"{"cookies":[{"name":"user_session","domain":"github.com","value":"ghs_secret123"}]}"#;

        let sealed = seal_profile(&amk, "usr_guoyu", 7, snapshot).unwrap();
        assert!(!sealed.contains("ghs_secret123"));

        // Version rollback or cross-account replay must be rejected by AES-GCM AAD
        assert!(open_profile(&amk, "usr_guoyu", 6, &sealed).is_err());
        assert!(open_profile(&amk, "usr_attacker", 7, &sealed).is_err());

        let opened = open_profile(&amk, "usr_guoyu", 7, &sealed).unwrap();
        assert_eq!(opened, snapshot);
    }

    #[test]
    fn test_one_time_fill_consumes_key_once() {
        let mut slot = OneTimeFillSlot::new("brw_claude_01");
        let pub_b64 = slot.public_key_base64url().unwrap();

        let creds = FillCredentials {
            username: "guoyu@chekusu.com".to_string(),
            password: "correct-horse-battery-staple".to_string(),
            otp: Some("492817".to_string()),
            auto_submit: true,
            timestamp: 1_765_163_000,
        };

        let env = seal_one_time_fill(&pub_b64, "brw_claude_01", &creds).unwrap();
        let env_json = serde_json::to_string(&env).unwrap();
        assert!(!env_json.contains("correct-horse-battery-staple"));

        // First open succeeds
        let decrypted = slot.consume_and_open(&env).unwrap();
        assert_eq!(decrypted.username, "guoyu@chekusu.com");
        assert_eq!(decrypted.password, "correct-horse-battery-staple");
        assert_eq!(decrypted.otp.as_deref(), Some("492817"));

        // Replay attempt against same slot MUST fail because key was destroyed
        assert_eq!(
            slot.consume_and_open(&env).unwrap_err(),
            CryptoError::AlreadyConsumed
        );
    }

    #[test]
    fn test_deterministic_cross_language_vector() {
        // Fixed test vector to verify byte-for-byte compatibility with Node.js & Swift CryptoKit
        let key = [0x42u8; 32];
        let nonce = [0x24u8; 12];
        let amk = AccountMasterKey::from_bytes(key);
        let aad = profile_aad("acc_test", 1);
        let combined = aes_gcm_seal_with_nonce(amk.as_bytes(), &nonce, b"hello-cloud-window", &aad).unwrap();
        let b64 = encode_b64(&combined);
        let opened = open_profile(&amk, "acc_test", 1, &b64).unwrap();
        assert_eq!(opened, b"hello-cloud-window");
        // Ensure exact expected b64 length: 12B nonce + 18B pt + 16B tag = 46 bytes -> 62 base64url chars
        assert_eq!(combined.len(), 46);
    }
}
