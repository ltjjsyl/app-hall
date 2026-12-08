use aes_gcm::{
    aead::{Aead, KeyInit, Payload},
    Aes256Gcm, Nonce,
};
use rand::rngs::OsRng;
use rand::RngCore;
use zeroize::Zeroizing;

use crate::error::{VaultError, VaultResult};

const AEAD_BLOB_VERSION_V1: u8 = 0x01;
const NONCE_LEN: usize = 12;
const TAG_LEN: usize = 16;

/// Encrypts `plaintext` with `AES-256-GCM` and binds `aad` (Additional Authenticated Data).
///
/// Output wire format: `[0x01 (1B version) || nonce (12B) || ciphertext || gcm_tag (16B)]`.
pub fn encrypt_aead(key: &[u8; 32], plaintext: &[u8], aad: &[u8]) -> VaultResult<Vec<u8>> {
    let cipher =
        Aes256Gcm::new_from_slice(key).map_err(|e| VaultError::CryptoError(e.to_string()))?;

    let mut nonce_bytes = [0u8; NONCE_LEN];
    OsRng.fill_bytes(&mut nonce_bytes);
    let nonce = Nonce::from_slice(&nonce_bytes);

    let ciphertext = cipher
        .encrypt(
            nonce,
            Payload {
                msg: plaintext,
                aad,
            },
        )
        .map_err(|_| VaultError::CryptoError("AES-256-GCM encryption failed".to_string()))?;

    let mut out = Vec::with_capacity(1 + NONCE_LEN + ciphertext.len());
    out.push(AEAD_BLOB_VERSION_V1);
    out.extend_from_slice(&nonce_bytes);
    out.extend_from_slice(&ciphertext);
    Ok(out)
}

/// Decrypts an `AES-256-GCM` wire blob, verifying both the authentication tag and `aad`.
/// Returns plaintext wrapped in `Zeroizing<Vec<u8>>` so decrypted buffers wipe automatically.
pub fn decrypt_aead(key: &[u8; 32], blob: &[u8], aad: &[u8]) -> VaultResult<Zeroizing<Vec<u8>>> {
    if blob.len() < 1 + NONCE_LEN + TAG_LEN {
        return Err(VaultError::AuthenticationFailed);
    }
    if blob[0] != AEAD_BLOB_VERSION_V1 {
        return Err(VaultError::CryptoError(format!(
            "unsupported ciphertext version: {}",
            blob[0]
        )));
    }

    let cipher =
        Aes256Gcm::new_from_slice(key).map_err(|e| VaultError::CryptoError(e.to_string()))?;
    let nonce = Nonce::from_slice(&blob[1..1 + NONCE_LEN]);
    let ciphertext = &blob[1 + NONCE_LEN..];

    let plaintext = cipher
        .decrypt(
            nonce,
            Payload {
                msg: ciphertext,
                aad,
            },
        )
        .map_err(|_| VaultError::AuthenticationFailed)?;

    Ok(Zeroizing::new(plaintext))
}

/// Domain-separated AAD constructors preventing ciphertext substitution and rollback attacks.
pub mod aad {
    pub fn user_private_key(account_id: &str) -> Vec<u8> {
        format!("onevault:v1:user_privkey:{account_id}").into_bytes()
    }

    pub fn biometric_slot(account_id: &str, slot_id: &str) -> Vec<u8> {
        format!("onevault:v1:biometric_muk:{account_id}:{slot_id}").into_bytes()
    }

    pub fn vault_key(vault_id: &str) -> Vec<u8> {
        format!("onevault:v1:vault_key:{vault_id}").into_bytes()
    }

    pub fn vault_metadata(vault_id: &str, revision: i64) -> Vec<u8> {
        format!("onevault:v1:vault_meta:{vault_id}:rev:{revision}").into_bytes()
    }

    pub fn item_overview(vault_id: &str, item_id: &str, revision: i64) -> Vec<u8> {
        format!("onevault:v1:item_overview:{vault_id}:{item_id}:rev:{revision}").into_bytes()
    }

    pub fn item_details(vault_id: &str, item_id: &str, revision: i64) -> Vec<u8> {
        format!("onevault:v1:item_details:{vault_id}:{item_id}:rev:{revision}").into_bytes()
    }

    pub fn item_history(vault_id: &str, item_id: &str, revision: i64) -> Vec<u8> {
        format!("onevault:v1:item_history:{vault_id}:{item_id}:rev:{revision}").into_bytes()
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn test_aead_aad_prevents_ciphertext_substitution() {
        let key = [0x42u8; 32];
        let aad1 = aad::item_details("vault-1", "item-a", 1);
        let aad2 = aad::item_details("vault-1", "item-b", 1);
        let aad_ov = aad::item_overview("vault-1", "item-a", 1);

        let ct = encrypt_aead(&key, b"super-secret-password", &aad1).unwrap();
        let pt = decrypt_aead(&key, &ct, &aad1).unwrap();
        assert_eq!(pt.as_slice(), b"super-secret-password");

        // Swapping ciphertext to another item_id or swapping details into overview MUST fail!
        assert!(matches!(
            decrypt_aead(&key, &ct, &aad2),
            Err(VaultError::AuthenticationFailed)
        ));
        assert!(matches!(
            decrypt_aead(&key, &ct, &aad_ov),
            Err(VaultError::AuthenticationFailed)
        ));
    }
}
