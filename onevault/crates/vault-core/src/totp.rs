use data_encoding::BASE32_NOPAD;
use hmac::{Hmac, Mac};
use serde::{Deserialize, Serialize};
use sha1::Sha1;
use sha2::{Sha256, Sha512};
use url::Url;
use zeroize::Zeroizing;

use crate::error::{VaultError, VaultResult};

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
pub enum TotpAlgorithm {
    Sha1,
    Sha256,
    Sha512,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct TotpCode {
    pub code: String,
    pub period: u64,
    pub remaining_seconds: u64,
    pub issuer: Option<String>,
    pub account_name: Option<String>,
}

#[derive(Clone)]
pub struct TotpConfig {
    secret: Zeroizing<Vec<u8>>,
    pub algorithm: TotpAlgorithm,
    pub digits: u32,
    pub period: u64,
    pub issuer: Option<String>,
    pub account_name: Option<String>,
}

impl TotpConfig {
    /// Parses either an `otpauth://totp/...` URI or a raw Base32 secret string.
    pub fn parse(input: &str) -> VaultResult<Self> {
        let trimmed = input.trim();
        if trimmed.is_empty() {
            return Err(VaultError::InvalidTotp("empty TOTP secret".to_string()));
        }

        if trimmed.to_ascii_lowercase().starts_with("otpauth://") {
            let parsed = Url::parse(trimmed)
                .map_err(|e| VaultError::InvalidTotp(format!("invalid otpauth URI: {e}")))?;

            if !parsed
                .host_str()
                .unwrap_or_default()
                .eq_ignore_ascii_case("totp")
            {
                return Err(VaultError::InvalidTotp(
                    "only otpauth://totp/ URIs are supported".to_string(),
                ));
            }

            let raw_label = parsed.path().trim_start_matches('/');
            let decoded_label = Self::percent_decode(raw_label);
            let (label_issuer, account_name) =
                if let Some((iss, acc)) = decoded_label.split_once(':') {
                    (Some(iss.trim().to_string()), Some(acc.trim().to_string()))
                } else if !decoded_label.is_empty() {
                    (None, Some(decoded_label))
                } else {
                    (None, None)
                };

            let mut secret_b32: Option<String> = None;
            let mut algorithm = TotpAlgorithm::Sha1;
            let mut digits: u32 = 6;
            let mut period: u64 = 30;
            let mut query_issuer: Option<String> = None;

            for (k, v) in parsed.query_pairs() {
                match k.to_ascii_lowercase().as_str() {
                    "secret" => secret_b32 = Some(v.into_owned()),
                    "issuer" => query_issuer = Some(v.into_owned()),
                    "algorithm" => {
                        algorithm = match v.to_ascii_uppercase().as_str() {
                            "SHA1" | "SHA-1" => TotpAlgorithm::Sha1,
                            "SHA256" | "SHA-256" => TotpAlgorithm::Sha256,
                            "SHA512" | "SHA-512" => TotpAlgorithm::Sha512,
                            other => {
                                return Err(VaultError::InvalidTotp(format!(
                                    "unsupported TOTP algorithm: {other}"
                                )))
                            }
                        };
                    }
                    "digits" => {
                        digits = v.parse::<u32>().map_err(|_| {
                            VaultError::InvalidTotp("invalid digits parameter".to_string())
                        })?;
                        if !(6..=8).contains(&digits) {
                            return Err(VaultError::InvalidTotp(
                                "TOTP digits must be between 6 and 8".to_string(),
                            ));
                        }
                    }
                    "period" => {
                        period = v.parse::<u64>().map_err(|_| {
                            VaultError::InvalidTotp("invalid period parameter".to_string())
                        })?;
                        if period == 0 {
                            return Err(VaultError::InvalidTotp(
                                "TOTP period must be > 0".to_string(),
                            ));
                        }
                    }
                    _ => {}
                }
            }

            let secret_str = secret_b32.ok_or_else(|| {
                VaultError::InvalidTotp("missing secret query parameter".to_string())
            })?;
            let secret = Self::decode_base32_secret(&secret_str)?;

            Ok(Self {
                secret,
                algorithm,
                digits,
                period,
                issuer: query_issuer.or(label_issuer),
                account_name,
            })
        } else {
            let secret = Self::decode_base32_secret(trimmed)?;
            Ok(Self {
                secret,
                algorithm: TotpAlgorithm::Sha1,
                digits: 6,
                period: 30,
                issuer: None,
                account_name: None,
            })
        }
    }

    pub fn from_raw_secret(
        secret_bytes: Vec<u8>,
        algorithm: TotpAlgorithm,
        digits: u32,
        period: u64,
    ) -> Self {
        Self {
            secret: Zeroizing::new(secret_bytes),
            algorithm,
            digits,
            period,
            issuer: None,
            account_name: None,
        }
    }

    /// Generates an RFC 6238 TOTP code at `unix_timestamp_secs`.
    pub fn generate_at(&self, unix_timestamp_secs: u64) -> VaultResult<TotpCode> {
        let counter = unix_timestamp_secs / self.period;
        let remaining_seconds = self.period - (unix_timestamp_secs % self.period);
        let counter_bytes = counter.to_be_bytes();

        let hash: Vec<u8> = match self.algorithm {
            TotpAlgorithm::Sha1 => {
                let mut mac = Hmac::<Sha1>::new_from_slice(&self.secret)
                    .map_err(|e| VaultError::InvalidTotp(e.to_string()))?;
                mac.update(&counter_bytes);
                mac.finalize().into_bytes().to_vec()
            }
            TotpAlgorithm::Sha256 => {
                let mut mac = Hmac::<Sha256>::new_from_slice(&self.secret)
                    .map_err(|e| VaultError::InvalidTotp(e.to_string()))?;
                mac.update(&counter_bytes);
                mac.finalize().into_bytes().to_vec()
            }
            TotpAlgorithm::Sha512 => {
                let mut mac = Hmac::<Sha512>::new_from_slice(&self.secret)
                    .map_err(|e| VaultError::InvalidTotp(e.to_string()))?;
                mac.update(&counter_bytes);
                mac.finalize().into_bytes().to_vec()
            }
        };

        let offset = (hash.last().copied().unwrap_or(0) & 0x0f) as usize;
        let binary = ((u32::from(hash[offset]) & 0x7f) << 24)
            | (u32::from(hash[offset + 1]) << 16)
            | (u32::from(hash[offset + 2]) << 8)
            | u32::from(hash[offset + 3]);

        let modulus = 10u32.pow(self.digits);
        let otp = binary % modulus;
        let code = format!("{:0width$}", otp, width = self.digits as usize);

        Ok(TotpCode {
            code,
            period: self.period,
            remaining_seconds,
            issuer: self.issuer.clone(),
            account_name: self.account_name.clone(),
        })
    }

    fn decode_base32_secret(raw: &str) -> VaultResult<Zeroizing<Vec<u8>>> {
        let normalized: String = raw
            .chars()
            .filter(|c| !c.is_whitespace() && *c != '-' && *c != '=')
            .map(|c| c.to_ascii_uppercase())
            .collect();

        if normalized.is_empty() {
            return Err(VaultError::InvalidTotp("empty Base32 secret".to_string()));
        }

        let decoded = BASE32_NOPAD
            .decode(normalized.as_bytes())
            .map_err(|_| VaultError::InvalidTotp("invalid Base32 secret encoding".to_string()))?;

        Ok(Zeroizing::new(decoded))
    }

    fn percent_decode(input: &str) -> String {
        let bytes = input.as_bytes();
        let mut out = Vec::with_capacity(bytes.len());
        let mut i = 0;
        while i < bytes.len() {
            if bytes[i] == b'%' && i + 2 < bytes.len() {
                if let (Some(h), Some(l)) = (
                    (bytes[i + 1] as char).to_digit(16),
                    (bytes[i + 2] as char).to_digit(16),
                ) {
                    out.push(((h << 4) | l) as u8);
                    i += 3;
                    continue;
                }
            }
            out.push(bytes[i]);
            i += 1;
        }
        String::from_utf8_lossy(&out).into_owned()
    }
}

/// Convenience helper to compute a TOTP code for `uri_or_secret` at `timestamp`.
pub fn generate_totp_code(uri_or_secret: &str, unix_timestamp_secs: u64) -> VaultResult<TotpCode> {
    let config = TotpConfig::parse(uri_or_secret)?;
    config.generate_at(unix_timestamp_secs)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn test_rfc6238_official_vectors() {
        // Official RFC 6238 Appendix B test vectors!
        let sha1_secret = b"12345678901234567890".to_vec();
        let sha256_secret = b"12345678901234567890123456789012".to_vec();
        let sha512_secret =
            b"1234567890123456789012345678901234567890123456789012345678901234".to_vec();

        let cfg1 = TotpConfig::from_raw_secret(sha1_secret, TotpAlgorithm::Sha1, 8, 30);
        assert_eq!(cfg1.generate_at(59).unwrap().code, "94287082");
        assert_eq!(cfg1.generate_at(1_111_111_109).unwrap().code, "07081804");
        assert_eq!(cfg1.generate_at(1_234_567_890).unwrap().code, "89005924");
        assert_eq!(cfg1.generate_at(2_000_000_000).unwrap().code, "69279037");

        let cfg256 = TotpConfig::from_raw_secret(sha256_secret, TotpAlgorithm::Sha256, 8, 30);
        assert_eq!(cfg256.generate_at(59).unwrap().code, "46119246");
        assert_eq!(cfg256.generate_at(1_234_567_890).unwrap().code, "91819424");

        let cfg512 = TotpConfig::from_raw_secret(sha512_secret, TotpAlgorithm::Sha512, 8, 30);
        assert_eq!(cfg512.generate_at(59).unwrap().code, "90693936");
        assert_eq!(cfg512.generate_at(1_234_567_890).unwrap().code, "93441116");
    }

    #[test]
    fn test_otpauth_uri_parsing() {
        let uri = "otpauth://totp/GitHub:alice%40example.com?secret=JBSWY3DPEHPK3PXP&issuer=GitHub&digits=6&period=30";
        let code = generate_totp_code(uri, 1_700_000_000).unwrap();
        assert_eq!(code.code.len(), 6);
        assert_eq!(code.issuer.as_deref(), Some("GitHub"));
        assert_eq!(code.account_name.as_deref(), Some("alice@example.com"));
        assert_eq!(code.remaining_seconds, 10); // 1700000000 % 30 == 20 -> 30 - 20 = 10
    }
}
