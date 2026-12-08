use argon2::{Algorithm, Argon2, Params, Version};
use hkdf::Hkdf;
use rand::rngs::OsRng;
use rand::RngCore;
use serde::{Deserialize, Serialize};
use sha2::Sha256;
use std::fmt;
use zeroize::{Zeroize, ZeroizeOnDrop};

use crate::crypto::secret_key::SecretKey;
use crate::error::{VaultError, VaultResult};

/// Argon2id parameter profile stored alongside the account header.
///
/// Using `MobileExtensionCompatible` (19 MiB, t=2, p=1 — OWASP recommended minimum)
/// ensures deterministic unlock across both macOS and iOS `ASCredentialProviderExtension`
/// (which enforces a ~48-60 MB process memory ceiling on iOS).
#[derive(Debug, Clone, Copy, Serialize, Deserialize, PartialEq, Eq)]
pub struct KdfParams {
    pub memory_kib: u32,
    pub iterations: u32,
    pub parallelism: u32,
}

impl KdfParams {
    /// Default cross-device profile safe for both macOS and iOS AutoFill Extension (19 MiB, t=2, p=1).
    pub fn apple_cross_platform() -> Self {
        Self {
            memory_kib: 19_456,
            iterations: 2,
            parallelism: 1,
        }
    }

    /// High-memory desktop profile (64 MiB, t=3, p=1) when iOS AutoFill relies exclusively on Biometric Keychain.
    pub fn desktop_high_security() -> Self {
        Self {
            memory_kib: 65_536,
            iterations: 3,
            parallelism: 1,
        }
    }

    /// Fast profile strictly for unit/integration testing (1 MiB, t=1, p=1).
    pub fn fast_test() -> Self {
        Self {
            memory_kib: 1_024,
            iterations: 1,
            parallelism: 1,
        }
    }
}

impl Default for KdfParams {
    fn default() -> Self {
        Self::apple_cross_platform()
    }
}

/// 256-bit Master Unlock Key (MUK) derived via Two-Secret Key Derivation (2SKD).
/// Automatically wiped from memory on drop.
#[derive(Clone, Zeroize, ZeroizeOnDrop)]
pub struct MasterUnlockKey {
    bytes: [u8; 32],
}

impl MasterUnlockKey {
    pub fn from_bytes(bytes: [u8; 32]) -> Self {
        Self { bytes }
    }

    pub fn as_bytes(&self) -> &[u8; 32] {
        &self.bytes
    }

    /// Generates a cryptographically random 32-byte salt for a new account.
    pub fn generate_salt() -> [u8; 32] {
        let mut salt = [0u8; 32];
        OsRng.fill_bytes(&mut salt);
        salt
    }

    /// Derives the Master Unlock Key (MUK) using 1Password's Two-Secret Key Derivation (2SKD) model:
    /// 1. Domain-separated Argon2id salt via HKDF(account_salt, account_id)
    /// 2. Slow password key via Argon2id(master_password, derived_salt)
    /// 3. High-entropy secret key stream via HKDF(secret_key.entropy(), account_salt)
    /// 4. XOR combination + final HKDF extraction -> 256-bit MUK
    pub fn derive_2skd(
        master_password: &str,
        secret_key: &SecretKey,
        account_salt: &[u8],
        account_id: &str,
        params: KdfParams,
    ) -> VaultResult<Self> {
        if master_password.is_empty() {
            return Err(VaultError::ValidationError(
                "master password cannot be empty".to_string(),
            ));
        }
        if account_salt.len() < 16 {
            return Err(VaultError::ValidationError(
                "account salt must be at least 16 bytes".to_string(),
            ));
        }

        // Step 1: Derive 16-byte Argon2 salt bound to account_id
        let mut argon_salt = [0u8; 16];
        let salt_hkdf = Hkdf::<Sha256>::new(Some(b"onevault-2skd-salt-v1"), account_salt);
        salt_hkdf
            .expand(account_id.as_bytes(), &mut argon_salt)
            .map_err(|e| VaultError::CryptoError(e.to_string()))?;

        // Step 2: Argon2id over Master Password
        let argon_params = Params::new(
            params.memory_kib,
            params.iterations,
            params.parallelism,
            Some(32),
        )
        .map_err(|e| VaultError::CryptoError(e.to_string()))?;

        let argon2 = Argon2::new(Algorithm::Argon2id, Version::V0x13, argon_params);
        let mut pw_key = zeroize::Zeroizing::new([0u8; 32]);
        argon2
            .hash_password_into(
                master_password.as_bytes(),
                &argon_salt,
                pw_key.as_mut_slice(),
            )
            .map_err(|e| VaultError::CryptoError(e.to_string()))?;
        argon_salt.zeroize();

        // Step 3: HKDF over 128-bit client Secret Key
        let mut sk_key = zeroize::Zeroizing::new([0u8; 32]);
        let sk_hkdf = Hkdf::<Sha256>::new(Some(account_salt), secret_key.entropy());
        sk_hkdf
            .expand(b"onevault-2skd-secret-key-v1", sk_key.as_mut_slice())
            .map_err(|e| VaultError::CryptoError(e.to_string()))?;

        // Step 4: Combine both secrets via XOR + final HKDF key separation
        let mut xored = zeroize::Zeroizing::new([0u8; 32]);
        for i in 0..32 {
            xored[i] = pw_key[i] ^ sk_key[i];
        }

        let mut muk_bytes = [0u8; 32];
        let muk_hkdf = Hkdf::<Sha256>::new(Some(account_salt), xored.as_slice());
        muk_hkdf
            .expand(b"onevault-muk-v1", &mut muk_bytes)
            .map_err(|e| VaultError::CryptoError(e.to_string()))?;

        Ok(Self { bytes: muk_bytes })
    }
}

impl fmt::Debug for MasterUnlockKey {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str("MasterUnlockKey([REDACTED])")
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn test_2skd_requires_both_password_and_secret_key() {
        let sk1 = SecretKey::generate();
        let sk2 = SecretKey::generate();
        let salt = MasterUnlockKey::generate_salt();
        let params = KdfParams::fast_test();

        let muk_base = MasterUnlockKey::derive_2skd(
            "correct-horse-battery-staple",
            &sk1,
            &salt,
            "acc-1",
            params,
        )
        .unwrap();
        let muk_same = MasterUnlockKey::derive_2skd(
            "correct-horse-battery-staple",
            &sk1,
            &salt,
            "acc-1",
            params,
        )
        .unwrap();
        assert_eq!(muk_base.as_bytes(), muk_same.as_bytes());

        // Different password -> completely different MUK
        let muk_wrong_pw =
            MasterUnlockKey::derive_2skd("wrong-password", &sk1, &salt, "acc-1", params).unwrap();
        assert_ne!(muk_base.as_bytes(), muk_wrong_pw.as_bytes());

        // Same password, different Secret Key -> completely different MUK
        let muk_wrong_sk = MasterUnlockKey::derive_2skd(
            "correct-horse-battery-staple",
            &sk2,
            &salt,
            "acc-1",
            params,
        )
        .unwrap();
        assert_ne!(muk_base.as_bytes(), muk_wrong_sk.as_bytes());

        // Different account_id -> completely different MUK (domain bound)
        let muk_wrong_acc = MasterUnlockKey::derive_2skd(
            "correct-horse-battery-staple",
            &sk1,
            &salt,
            "acc-2",
            params,
        )
        .unwrap();
        assert_ne!(muk_base.as_bytes(), muk_wrong_acc.as_bytes());
    }
}
