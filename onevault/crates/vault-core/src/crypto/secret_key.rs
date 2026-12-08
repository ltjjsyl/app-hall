use data_encoding::BASE32_NOPAD;
use rand::rngs::OsRng;
use rand::RngCore;
use sha2::{Digest, Sha256};
use std::fmt;
use zeroize::{Zeroize, ZeroizeOnDrop};

use crate::error::{VaultError, VaultResult};

const SECRET_KEY_VERSION_PREFIX: &str = "A3";
const CHECKSUM_DOMAIN: &[u8] = b"onevault-secret-key-checksum-v1";

/// 1Password-style 128-bit high-entropy client-side Secret Key.
///
/// Format: `A3-XXXXXXXX-XXXXXXXX-XXXXXXXX-XXXXXXXX`
/// - `A3`: format version identifier
/// - 32 Base32 characters encoding 16 bytes (128 bits) of CSPRNG entropy
///   plus 4 bytes (32 bits) of SHA-256 integrity checksum.
#[derive(Clone, Zeroize, ZeroizeOnDrop)]
pub struct SecretKey {
    entropy: [u8; 16],
}

impl SecretKey {
    /// Generates a new cryptographically random 128-bit Secret Key.
    pub fn generate() -> Self {
        let mut entropy = [0u8; 16];
        OsRng.fill_bytes(&mut entropy);
        Self { entropy }
    }

    /// Constructs a `SecretKey` directly from 16 raw entropy bytes.
    pub fn from_entropy(entropy: [u8; 16]) -> Self {
        Self { entropy }
    }

    /// Parses and validates a formatted Secret Key string (case-insensitive, ignores spaces/hyphens).
    pub fn parse(formatted: &str) -> VaultResult<Self> {
        let cleaned: String = formatted
            .trim()
            .chars()
            .filter(|c| !c.is_whitespace() && *c != '-')
            .map(|c| c.to_ascii_uppercase())
            .collect();

        if !cleaned.starts_with(SECRET_KEY_VERSION_PREFIX) {
            return Err(VaultError::InvalidSecretKey(
                "missing 'A3' version prefix".to_string(),
            ));
        }

        let payload_b32 = &cleaned[SECRET_KEY_VERSION_PREFIX.len()..];
        if payload_b32.len() != 32 {
            return Err(VaultError::InvalidSecretKey(format!(
                "expected 32 Base32 characters after prefix, got {}",
                payload_b32.len()
            )));
        }

        let mut decoded = BASE32_NOPAD
            .decode(payload_b32.as_bytes())
            .map_err(|_| VaultError::InvalidSecretKey("invalid Base32 characters".to_string()))?;

        if decoded.len() != 20 {
            decoded.zeroize();
            return Err(VaultError::InvalidSecretKey(
                "decoded length mismatch".to_string(),
            ));
        }

        let mut entropy = [0u8; 16];
        entropy.copy_from_slice(&decoded[..16]);
        let provided_checksum = [decoded[16], decoded[17], decoded[18], decoded[19]];
        decoded.zeroize();

        let expected_checksum = Self::compute_checksum(&entropy);
        if provided_checksum != expected_checksum {
            entropy.zeroize();
            return Err(VaultError::InvalidSecretKey(
                "checksum verification failed (typo detected)".to_string(),
            ));
        }

        Ok(Self { entropy })
    }

    /// Formats the Secret Key as `A3-XXXXXXXX-XXXXXXXX-XXXXXXXX-XXXXXXXX` for display or Emergency Kit export.
    pub fn format(&self) -> String {
        let checksum = Self::compute_checksum(&self.entropy);
        let mut raw = [0u8; 20];
        raw[..16].copy_from_slice(&self.entropy);
        raw[16..].copy_from_slice(&checksum);

        let encoded = BASE32_NOPAD.encode(&raw);
        raw.zeroize();

        format!(
            "{}-{}-{}-{}-{}",
            SECRET_KEY_VERSION_PREFIX,
            &encoded[0..8],
            &encoded[8..16],
            &encoded[16..24],
            &encoded[24..32]
        )
    }

    /// Returns the raw 128-bit entropy slice for 2SKD key derivation.
    pub(crate) fn entropy(&self) -> &[u8; 16] {
        &self.entropy
    }

    fn compute_checksum(entropy: &[u8; 16]) -> [u8; 4] {
        let mut hasher = Sha256::new();
        hasher.update(CHECKSUM_DOMAIN);
        hasher.update(entropy);
        let digest = hasher.finalize();
        [digest[0], digest[1], digest[2], digest[3]]
    }
}

impl fmt::Debug for SecretKey {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str("SecretKey([REDACTED])")
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn test_secret_key_roundtrip_and_formatting() {
        let sk = SecretKey::generate();
        let formatted = sk.format();
        assert!(formatted.starts_with("A3-"));
        assert_eq!(formatted.len(), 38); // "A3" + 4 * ("-" + 8 chars)

        // Case-insensitive & whitespace tolerant parsing
        let lower = formatted.to_lowercase().replace('-', " ");
        let parsed = SecretKey::parse(&lower).expect("should parse valid secret key");
        assert_eq!(sk.entropy(), parsed.entropy());
    }

    #[test]
    fn test_secret_key_detects_single_char_typo() {
        let sk = SecretKey::generate();
        let mut chars: Vec<char> = sk.format().chars().collect();
        // Flip one character in the payload
        chars[5] = if chars[5] == 'A' { 'B' } else { 'A' };
        let corrupted: String = chars.into_iter().collect();

        let err = SecretKey::parse(&corrupted).unwrap_err();
        assert!(matches!(err, VaultError::InvalidSecretKey(_)));
    }
}
