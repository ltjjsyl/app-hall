use hkdf::Hkdf;
use rand::rngs::OsRng;
use rand::RngCore;
use sha2::Sha256;
use std::fmt;
use x25519_dalek::{PublicKey, StaticSecret};
use zeroize::{Zeroize, ZeroizeOnDrop};

use crate::crypto::aead::{aad, decrypt_aead, encrypt_aead};
use crate::crypto::kdf::MasterUnlockKey;
use crate::error::{VaultError, VaultResult};

const ECIES_VERSION_V1: u8 = 0x01;

/// 256-bit symmetric key dedicated to encrypting a single Vault's metadata, Overviews, and Details.
#[derive(Clone, Zeroize, ZeroizeOnDrop)]
pub struct VaultKey {
    bytes: [u8; 32],
}

impl VaultKey {
    pub fn generate() -> Self {
        let mut bytes = [0u8; 32];
        OsRng.fill_bytes(&mut bytes);
        Self { bytes }
    }

    pub fn from_bytes(bytes: [u8; 32]) -> Self {
        Self { bytes }
    }

    pub fn as_bytes(&self) -> &[u8; 32] {
        &self.bytes
    }
}

impl fmt::Debug for VaultKey {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str("VaultKey([REDACTED])")
    }
}

/// User's asymmetric X25519 keypair.
///
/// The private key is encrypted at rest by `MUK`, while `PublicKey` wraps per-vault `VaultKey`s.
/// This enables:
/// 1. O(1) Master Password rotation (only re-encrypting this 32-byte private key).
/// 2. Zero-knowledge multi-vault sharing across users/devices via public key wrapping.
#[derive(ZeroizeOnDrop)]
pub struct UserKeyPair {
    private_bytes: [u8; 32],
    #[zeroize(skip)]
    public_bytes: [u8; 32],
}

impl UserKeyPair {
    pub fn generate() -> Self {
        let mut raw = [0u8; 32];
        OsRng.fill_bytes(&mut raw);
        let secret = StaticSecret::from(raw);
        let public = PublicKey::from(&secret);
        let private_bytes = secret.to_bytes();
        raw.zeroize();
        Self {
            private_bytes,
            public_bytes: public.to_bytes(),
        }
    }

    pub fn from_private_bytes(private_bytes: [u8; 32]) -> Self {
        let secret = StaticSecret::from(private_bytes);
        let public = PublicKey::from(&secret);
        Self {
            private_bytes: secret.to_bytes(),
            public_bytes: public.to_bytes(),
        }
    }

    pub fn public_key_bytes(&self) -> &[u8; 32] {
        &self.public_bytes
    }

    /// Encrypts the user's private key under `MUK`.
    pub fn encrypt_private_key(
        &self,
        muk: &MasterUnlockKey,
        account_id: &str,
    ) -> VaultResult<Vec<u8>> {
        encrypt_aead(
            muk.as_bytes(),
            &self.private_bytes,
            &aad::user_private_key(account_id),
        )
    }

    /// Decrypts the user's private key using `MUK`.
    pub fn decrypt_private_key(
        muk: &MasterUnlockKey,
        account_id: &str,
        encrypted_private_key: &[u8],
    ) -> VaultResult<Self> {
        let decrypted = decrypt_aead(
            muk.as_bytes(),
            encrypted_private_key,
            &aad::user_private_key(account_id),
        )?;
        if decrypted.len() != 32 {
            return Err(VaultError::CryptoError(
                "invalid user private key length".to_string(),
            ));
        }
        let mut priv_bytes = [0u8; 32];
        priv_bytes.copy_from_slice(&decrypted);
        Ok(Self::from_private_bytes(priv_bytes))
    }

    /// Wraps a `VaultKey` to `recipient_public_key` using X25519 ECIES + HKDF-SHA256 + AES-256-GCM.
    /// Wire format: `[0x01 (1B) || ephemeral_pubkey (32B) || aead_ciphertext]`.
    pub fn wrap_vault_key_for_recipient(
        recipient_public_key: &[u8; 32],
        vault_id: &str,
        vault_key: &VaultKey,
    ) -> VaultResult<Vec<u8>> {
        let mut eph_raw = [0u8; 32];
        OsRng.fill_bytes(&mut eph_raw);
        let eph_secret = StaticSecret::from(eph_raw);
        eph_raw.zeroize();
        let eph_public = PublicKey::from(&eph_secret);

        let recipient_pub = PublicKey::from(*recipient_public_key);
        let shared_secret = eph_secret.diffie_hellman(&recipient_pub);

        let wrap_key = Self::derive_ecies_wrap_key(
            shared_secret.as_bytes(),
            eph_public.as_bytes(),
            recipient_public_key,
        )?;

        let encrypted_vk =
            encrypt_aead(&wrap_key, vault_key.as_bytes(), &aad::vault_key(vault_id))?;

        let mut out = Vec::with_capacity(1 + 32 + encrypted_vk.len());
        out.push(ECIES_VERSION_V1);
        out.extend_from_slice(eph_public.as_bytes());
        out.extend_from_slice(&encrypted_vk);
        Ok(out)
    }

    /// Unwraps a `VaultKey` using this user's X25519 private key.
    pub fn unwrap_vault_key(&self, vault_id: &str, wrapped_blob: &[u8]) -> VaultResult<VaultKey> {
        if wrapped_blob.len() < 1 + 32 + 29 {
            return Err(VaultError::AuthenticationFailed);
        }
        if wrapped_blob[0] != ECIES_VERSION_V1 {
            return Err(VaultError::CryptoError(
                "unsupported ECIES envelope version".to_string(),
            ));
        }

        let mut eph_pub_bytes = [0u8; 32];
        eph_pub_bytes.copy_from_slice(&wrapped_blob[1..33]);
        let eph_public = PublicKey::from(eph_pub_bytes);

        let user_secret = StaticSecret::from(self.private_bytes);
        let shared_secret = user_secret.diffie_hellman(&eph_public);

        let wrap_key = Self::derive_ecies_wrap_key(
            shared_secret.as_bytes(),
            &eph_pub_bytes,
            &self.public_bytes,
        )?;

        let decrypted = decrypt_aead(&wrap_key, &wrapped_blob[33..], &aad::vault_key(vault_id))?;
        if decrypted.len() != 32 {
            return Err(VaultError::CryptoError(
                "invalid unwrapped VaultKey length".to_string(),
            ));
        }

        let mut vk_bytes = [0u8; 32];
        vk_bytes.copy_from_slice(&decrypted);
        Ok(VaultKey::from_bytes(vk_bytes))
    }

    fn derive_ecies_wrap_key(
        shared_secret: &[u8; 32],
        ephemeral_pub: &[u8; 32],
        recipient_pub: &[u8; 32],
    ) -> VaultResult<zeroize::Zeroizing<[u8; 32]>> {
        let mut salt = [0u8; 64];
        salt[..32].copy_from_slice(ephemeral_pub);
        salt[32..].copy_from_slice(recipient_pub);

        let hk = Hkdf::<Sha256>::new(Some(&salt), shared_secret);
        let mut wrap_key = zeroize::Zeroizing::new([0u8; 32]);
        hk.expand(b"onevault-ecies-vault-key-v1", wrap_key.as_mut_slice())
            .map_err(|e| VaultError::CryptoError(e.to_string()))?;
        Ok(wrap_key)
    }
}

/// Generates a hardware-keychain-storable 32-byte `biometric_key` and wraps `MUK` for fast
/// Touch ID / Face ID unlock (critical for iOS AutoFill Extension < 50MB memory limit).
pub fn wrap_muk_for_biometrics(
    muk: &MasterUnlockKey,
    account_id: &str,
    slot_id: &str,
) -> VaultResult<(zeroize::Zeroizing<[u8; 32]>, Vec<u8>)> {
    let mut biometric_key = zeroize::Zeroizing::new([0u8; 32]);
    OsRng.fill_bytes(biometric_key.as_mut_slice());
    let encrypted_muk = encrypt_aead(
        &biometric_key,
        muk.as_bytes(),
        &aad::biometric_slot(account_id, slot_id),
    )?;
    Ok((biometric_key, encrypted_muk))
}

/// Unwraps `MUK` using the 32-byte `biometric_key` released by Apple Secure Enclave Keychain.
pub fn unwrap_muk_from_biometrics(
    biometric_key: &[u8; 32],
    account_id: &str,
    slot_id: &str,
    encrypted_muk: &[u8],
) -> VaultResult<MasterUnlockKey> {
    let decrypted = decrypt_aead(
        biometric_key,
        encrypted_muk,
        &aad::biometric_slot(account_id, slot_id),
    )?;
    if decrypted.len() != 32 {
        return Err(VaultError::AuthenticationFailed);
    }
    let mut muk_bytes = [0u8; 32];
    muk_bytes.copy_from_slice(&decrypted);
    Ok(MasterUnlockKey::from_bytes(muk_bytes))
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::crypto::kdf::KdfParams;
    use crate::crypto::secret_key::SecretKey;

    #[test]
    fn test_envelope_hierarchy_and_o1_password_rotation() {
        let account_id = "acc-envelope-test";
        let sk = SecretKey::generate();
        let salt1 = MasterUnlockKey::generate_salt();
        let muk1 = MasterUnlockKey::derive_2skd(
            "old-master-password",
            &sk,
            &salt1,
            account_id,
            KdfParams::fast_test(),
        )
        .unwrap();

        let keypair = UserKeyPair::generate();
        let enc_priv1 = keypair.encrypt_private_key(&muk1, account_id).unwrap();

        let vault_key = VaultKey::generate();
        let wrapped_vk = UserKeyPair::wrap_vault_key_for_recipient(
            keypair.public_key_bytes(),
            "vault-personal",
            &vault_key,
        )
        .unwrap();

        // Rotate Master Password WITHOUT touching `wrapped_vk`!
        let salt2 = MasterUnlockKey::generate_salt();
        let muk2 = MasterUnlockKey::derive_2skd(
            "new-master-password-2026!",
            &sk,
            &salt2,
            account_id,
            KdfParams::fast_test(),
        )
        .unwrap();
        let recovered_kp = UserKeyPair::decrypt_private_key(&muk1, account_id, &enc_priv1).unwrap();
        let enc_priv2 = recovered_kp.encrypt_private_key(&muk2, account_id).unwrap();

        // Unlock with new MUK and verify original wrapped_vk still unwraps identically
        let kp_after_rotation =
            UserKeyPair::decrypt_private_key(&muk2, account_id, &enc_priv2).unwrap();
        let unwrapped_vk = kp_after_rotation
            .unwrap_vault_key("vault-personal", &wrapped_vk)
            .unwrap();
        assert_eq!(vault_key.as_bytes(), unwrapped_vk.as_bytes());
    }

    #[test]
    fn test_biometric_muk_wrapping() {
        let muk = MasterUnlockKey::from_bytes([0xAB; 32]);
        let (bio_key, enc_muk) = wrap_muk_for_biometrics(&muk, "acc-1", "touch-id-mac").unwrap();
        let recovered =
            unwrap_muk_from_biometrics(&bio_key, "acc-1", "touch-id-mac", &enc_muk).unwrap();
        assert_eq!(muk.as_bytes(), recovered.as_bytes());
    }
}
