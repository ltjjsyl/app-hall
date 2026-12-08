use serde::{Deserialize, Serialize};
use sha1::Sha1;
use sha2::{Digest, Sha256};
use std::collections::HashMap;

use crate::generator::{estimate_password_entropy, PasswordStrength};
use crate::models::item::{DecryptedItem, ItemCategory};

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
pub enum WatchtowerSeverity {
    Critical,
    Warning,
    Advisory,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
pub enum WatchtowerIssueKind {
    WeakPassword,
    ReusedPassword,
    MissingTwoFactor,
    InsecureHttpUrl,
    ExpiredCredential,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct WatchtowerFinding {
    pub item_id: String,
    pub vault_id: String,
    pub item_title: String,
    pub kind: WatchtowerIssueKind,
    pub severity: WatchtowerSeverity,
    pub message: String,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct WatchtowerReport {
    pub total_items_scanned: usize,
    pub total_logins_scanned: usize,
    pub overall_score: u32,
    pub weak_password_count: usize,
    pub reused_password_count: usize,
    pub missing_2fa_count: usize,
    pub insecure_url_count: usize,
    pub expired_credential_count: usize,
    pub findings: Vec<WatchtowerFinding>,
}

/// Computes the Have I Been Pwned (HIBP) `k-Anonymity` SHA-1 split `(5_char_prefix, 35_char_suffix)`
/// in uppercase hex. Only `prefix` is ever sent over HTTPS to `api.pwnedpasswords.com/range/{prefix}`.
pub fn hibp_k_anonymity_hash(password: &str) -> (String, String) {
    let mut hasher = Sha1::new();
    hasher.update(password.as_bytes());
    let digest = hasher.finalize();
    let hex_upper = digest
        .iter()
        .map(|b| format!("{b:02X}"))
        .collect::<String>();
    (hex_upper[..5].to_string(), hex_upper[5..].to_string())
}

/// Audits decrypted items locally in memory and produces a zero-secret Watchtower report.
pub fn run_watchtower_audit(items: &[DecryptedItem], now_unix_secs: i64) -> WatchtowerReport {
    let mut findings = Vec::new();
    let mut weak_password_count = 0usize;
    let mut reused_password_count = 0usize;
    let mut missing_2fa_count = 0usize;
    let mut insecure_url_count = 0usize;
    let mut expired_credential_count = 0usize;
    let mut total_logins_scanned = 0usize;

    // Map blinded SHA-256(password) -> Vec<(item_id, vault_id, title)> to detect reuse without keeping raw strings
    let mut password_fingerprints: HashMap<[u8; 32], Vec<(String, String, String)>> =
        HashMap::new();

    let active_items: Vec<&DecryptedItem> = items
        .iter()
        .filter(|i| i.summary.deleted_at.is_none())
        .collect();

    for item in &active_items {
        let summary = &item.summary;
        let overview = &summary.overview;
        let details = &item.details;

        if overview.category == ItemCategory::Login {
            total_logins_scanned += 1;

            if let Some(ref pw) = details.password {
                let (bits, strength) = estimate_password_entropy(pw);
                if matches!(
                    strength,
                    PasswordStrength::VeryWeak | PasswordStrength::Weak
                ) {
                    weak_password_count += 1;
                    findings.push(WatchtowerFinding {
                        item_id: summary.id.clone(),
                        vault_id: summary.vault_id.clone(),
                        item_title: overview.title.clone(),
                        kind: WatchtowerIssueKind::WeakPassword,
                        severity: if strength == PasswordStrength::VeryWeak {
                            WatchtowerSeverity::Critical
                        } else {
                            WatchtowerSeverity::Warning
                        },
                        message: format!(
                            "Password entropy is low ({bits:.1} bits); replace with a 20+ character generated password"
                        ),
                    });
                }

                if !pw.is_empty() {
                    let mut sha = Sha256::new();
                    sha.update(b"onevault-watchtower-reuse-v1:");
                    sha.update(pw.as_bytes());
                    let fp: [u8; 32] = sha.finalize().into();
                    password_fingerprints.entry(fp).or_default().push((
                        summary.id.clone(),
                        summary.vault_id.clone(),
                        overview.title.clone(),
                    ));
                }
            }

            if !overview.has_totp && details.totp_uri.is_none() {
                missing_2fa_count += 1;
                findings.push(WatchtowerFinding {
                    item_id: summary.id.clone(),
                    vault_id: summary.vault_id.clone(),
                    item_title: overview.title.clone(),
                    kind: WatchtowerIssueKind::MissingTwoFactor,
                    severity: WatchtowerSeverity::Advisory,
                    message: "No TOTP two-factor authentication configured".to_string(),
                });
            }

            if overview.urls.iter().any(|u| {
                let lower = u.trim().to_ascii_lowercase();
                lower.starts_with("http://")
                    && !lower.starts_with("http://localhost")
                    && !lower.starts_with("http://127.0.0.1")
            }) {
                insecure_url_count += 1;
                findings.push(WatchtowerFinding {
                    item_id: summary.id.clone(),
                    vault_id: summary.vault_id.clone(),
                    item_title: overview.title.clone(),
                    kind: WatchtowerIssueKind::InsecureHttpUrl,
                    severity: WatchtowerSeverity::Warning,
                    message: "Login URL uses unencrypted HTTP instead of HTTPS".to_string(),
                });
            }
        }

        if let Some(ref api) = details.api_credential {
            if let Some(exp) = api.expires_at {
                if exp <= now_unix_secs {
                    expired_credential_count += 1;
                    findings.push(WatchtowerFinding {
                        item_id: summary.id.clone(),
                        vault_id: summary.vault_id.clone(),
                        item_title: overview.title.clone(),
                        kind: WatchtowerIssueKind::ExpiredCredential,
                        severity: WatchtowerSeverity::Warning,
                        message: "API credential has expired and should be rotated".to_string(),
                    });
                }
            }
        }
    }

    for group in password_fingerprints.values() {
        if group.len() > 1 {
            reused_password_count += group.len();
            for (item_id, vault_id, title) in group {
                findings.push(WatchtowerFinding {
                    item_id: item_id.clone(),
                    vault_id: vault_id.clone(),
                    item_title: title.clone(),
                    kind: WatchtowerIssueKind::ReusedPassword,
                    severity: WatchtowerSeverity::Critical,
                    message: format!("Password is reused across {} items", group.len()),
                });
            }
        }
    }

    // Calculate health score (0..=100)
    let penalty = (weak_password_count * 15)
        + (reused_password_count * 12)
        + (insecure_url_count * 8)
        + (expired_credential_count * 8)
        + (missing_2fa_count * 4);
    let overall_score = if active_items.is_empty() {
        100
    } else {
        100u32.saturating_sub(penalty.min(100) as u32)
    };

    WatchtowerReport {
        total_items_scanned: active_items.len(),
        total_logins_scanned,
        overall_score,
        weak_password_count,
        reused_password_count,
        missing_2fa_count,
        insecure_url_count,
        expired_credential_count,
        findings,
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn test_hibp_k_anonymity_vector() {
        // SHA-1("password") = 5BAA61E4C9B93F3F0682250B6CF8331B7EE68FD8
        let (prefix, suffix) = hibp_k_anonymity_hash("password");
        assert_eq!(prefix, "5BAA6");
        assert_eq!(suffix, "1E4C9B93F3F0682250B6CF8331B7EE68FD8");
    }
}
