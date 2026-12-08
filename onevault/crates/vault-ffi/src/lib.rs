use std::sync::{Arc, Mutex};

use vault_core::crypto::kdf::KdfParams;
use vault_core::error::VaultError;
use vault_core::generator::{
    generate_passphrase, generate_password, PassphrasePolicy, PasswordPolicy,
};
use vault_core::models::item::{ItemCategory, ItemDetails, ItemOverview};
use vault_core::sync::engine::{AccountBootstrapRecord, SyncDeltaBundle};
use vault_core::watchtower::hibp_k_anonymity_hash;
use vault_core::VaultSession;

uniffi::setup_scaffolding!();

#[derive(Debug, thiserror::Error, uniffi::Error)]
pub enum FfiVaultError {
    #[error("Invalid Secret Key: {message}")]
    InvalidSecretKey { message: String },
    #[error("Authentication failed: invalid Master Password or Secret Key")]
    AuthenticationFailed,
    #[error("Vault is currently locked")]
    VaultLocked,
    #[error("Vault is already initialized")]
    AlreadyInitialized,
    #[error("Vault is not initialized")]
    NotInitialized,
    #[error("Entity not found: {entity}")]
    NotFound { entity: String },
    #[error("Vault operation failed: {message}")]
    OperationFailed { message: String },
}

impl From<VaultError> for FfiVaultError {
    fn from(err: VaultError) -> Self {
        match err {
            VaultError::InvalidSecretKey(message) => FfiVaultError::InvalidSecretKey { message },
            VaultError::AuthenticationFailed => FfiVaultError::AuthenticationFailed,
            VaultError::VaultLocked => FfiVaultError::VaultLocked,
            VaultError::AlreadyInitialized => FfiVaultError::AlreadyInitialized,
            VaultError::NotInitialized => FfiVaultError::NotInitialized,
            VaultError::NotFound(entity) => FfiVaultError::NotFound { entity },
            other => FfiVaultError::OperationFailed {
                message: other.to_string(),
            },
        }
    }
}

#[derive(Debug, Clone, uniffi::Record)]
pub struct FfiVaultSummary {
    pub id: String,
    pub name: String,
    pub description: String,
    pub icon: String,
    pub revision: i64,
    pub updated_at: i64,
}

#[derive(Debug, Clone, uniffi::Record)]
pub struct FfiInitBundle {
    pub account_id: String,
    pub email: String,
    pub secret_key: String,
    pub default_vault: FfiVaultSummary,
}

#[derive(Debug, Clone, uniffi::Record)]
pub struct FfiItemSummary {
    pub id: String,
    pub vault_id: String,
    pub title: String,
    pub subtitle: String,
    pub category: String,
    pub urls: Vec<String>,
    pub app_identifiers: Vec<String>,
    pub tags: Vec<String>,
    pub favorite: bool,
    pub has_totp: bool,
    pub revision: i64,
    pub updated_at: i64,
    pub is_deleted: bool,
}

#[derive(Debug, Clone, uniffi::Record)]
pub struct FfiLoginItemInput {
    pub vault_id: String,
    pub title: String,
    pub username: String,
    pub password: String,
    pub totp_uri: Option<String>,
    pub urls: Vec<String>,
    pub app_identifiers: Vec<String>,
    pub notes: String,
    pub tags: Vec<String>,
    pub favorite: bool,
}

#[derive(Debug, Clone, uniffi::Record)]
pub struct FfiPasswordHistoryEntry {
    pub password: String,
    pub replaced_at: i64,
}

#[derive(Debug, Clone, uniffi::Record)]
pub struct FfiItemDetail {
    pub summary: FfiItemSummary,
    pub username: Option<String>,
    pub password: Option<String>,
    pub totp_uri: Option<String>,
    pub notes: String,
    pub password_history: Vec<FfiPasswordHistoryEntry>,
}

#[derive(Debug, Clone, uniffi::Record)]
pub struct FfiTotpCode {
    pub code: String,
    pub period: u64,
    pub remaining_seconds: u64,
}

#[derive(Debug, Clone, uniffi::Record)]
pub struct FfiAutoFillCandidate {
    pub item: FfiItemSummary,
    pub score: u32,
    pub matched_target: String,
}

#[derive(Debug, Clone, uniffi::Record)]
pub struct FfiResolvedCredential {
    pub item_id: String,
    pub title: String,
    pub username: String,
    pub password: String,
    pub totp_code: Option<String>,
}

#[derive(Debug, Clone, uniffi::Record)]
pub struct FfiGeneratedSecret {
    pub value: String,
    pub entropy_bits: f64,
    pub strength_label: String,
}

#[derive(Debug, Clone, uniffi::Record)]
pub struct FfiHibpQuery {
    pub prefix_5: String,
    pub suffix_35: String,
}

#[derive(Debug, Clone, uniffi::Record)]
pub struct FfiWatchtowerFinding {
    pub item_id: String,
    pub item_title: String,
    pub kind: String,
    pub severity: String,
    pub message: String,
}

#[derive(Debug, Clone, uniffi::Record)]
pub struct FfiWatchtowerReport {
    pub total_items_scanned: u32,
    pub overall_score: u32,
    pub weak_password_count: u32,
    pub reused_password_count: u32,
    pub missing_2fa_count: u32,
    pub findings: Vec<FfiWatchtowerFinding>,
}

#[derive(Debug, Clone, uniffi::Record)]
pub struct FfiImportStats {
    pub vaults_created: u32,
    pub items_imported: u32,
}

#[derive(Debug, Clone, uniffi::Record)]
pub struct FfiSyncStats {
    pub vaults_upserted: u32,
    pub items_upserted: u32,
    pub conflicts_archived: u32,
}

fn map_vault(v: vault_core::models::vault::VaultSummary) -> FfiVaultSummary {
    FfiVaultSummary {
        id: v.id,
        name: v.name,
        description: v.description,
        icon: v.icon,
        revision: v.revision,
        updated_at: v.updated_at,
    }
}

fn map_item_summary(s: vault_core::models::item::ItemSummary) -> FfiItemSummary {
    FfiItemSummary {
        id: s.id,
        vault_id: s.vault_id,
        title: s.overview.title,
        subtitle: s.overview.subtitle,
        category: s.overview.category.as_str().to_string(),
        urls: s.overview.urls,
        app_identifiers: s.overview.app_identifiers,
        tags: s.overview.tags,
        favorite: s.overview.favorite,
        has_totp: s.overview.has_totp,
        revision: s.revision,
        updated_at: s.updated_at,
        is_deleted: s.deleted_at.is_some(),
    }
}

/// Thread-safe UniFFI client consumed directly by macOS & iOS SwiftUI apps and AutoFill Extensions.
#[derive(uniffi::Object)]
pub struct OneVaultClient {
    inner: Mutex<VaultSession>,
}

#[uniffi::export]
impl OneVaultClient {
    #[uniffi::constructor]
    pub fn open(db_path: String) -> Result<Arc<Self>, FfiVaultError> {
        let session = VaultSession::open(db_path)?;
        Ok(Arc::new(Self {
            inner: Mutex::new(session),
        }))
    }

    #[uniffi::constructor]
    pub fn open_in_memory() -> Result<Arc<Self>, FfiVaultError> {
        let session = VaultSession::open_in_memory()?;
        Ok(Arc::new(Self {
            inner: Mutex::new(session),
        }))
    }

    pub fn is_initialized(&self) -> Result<bool, FfiVaultError> {
        let guard = self.lock_session()?;
        Ok(guard.is_initialized()?)
    }

    pub fn is_unlocked(&self) -> Result<bool, FfiVaultError> {
        let guard = self.lock_session()?;
        Ok(guard.is_unlocked())
    }

    pub fn account_email(&self) -> Result<Option<String>, FfiVaultError> {
        let guard = self.lock_session()?;
        Ok(guard.account_email()?)
    }

    pub fn initialize_account(
        &self,
        email: String,
        master_password: String,
    ) -> Result<FfiInitBundle, FfiVaultError> {
        let mut guard = self.lock_session()?;
        let bundle = guard.initialize_account(
            &email,
            &master_password,
            KdfParams::apple_cross_platform(),
        )?;
        Ok(FfiInitBundle {
            account_id: bundle.account_id,
            email: bundle.email,
            secret_key: bundle.secret_key,
            default_vault: map_vault(bundle.default_vault),
        })
    }

    pub fn unlock(&self, master_password: String, secret_key: String) -> Result<(), FfiVaultError> {
        let mut guard = self.lock_session()?;
        guard.unlock(&master_password, &secret_key)?;
        Ok(())
    }

    pub fn lock(&self) -> Result<(), FfiVaultError> {
        let mut guard = self.lock_session()?;
        guard.lock();
        Ok(())
    }

    pub fn enroll_biometric_unlock(&self, slot_id: String) -> Result<Vec<u8>, FfiVaultError> {
        let guard = self.lock_session()?;
        let key = guard.enroll_biometric_unlock(&slot_id)?;
        Ok(key.to_vec())
    }

    pub fn unlock_with_biometric(
        &self,
        slot_id: String,
        biometric_key: Vec<u8>,
    ) -> Result<(), FfiVaultError> {
        if biometric_key.len() != 32 {
            return Err(FfiVaultError::AuthenticationFailed);
        }
        let mut key_arr = [0u8; 32];
        key_arr.copy_from_slice(&biometric_key);
        let mut guard = self.lock_session()?;
        let res = guard.unlock_with_biometric(&slot_id, &key_arr);
        key_arr.fill(0);
        res?;
        Ok(())
    }

    pub fn revoke_biometric_unlock(&self, slot_id: String) -> Result<(), FfiVaultError> {
        let guard = self.lock_session()?;
        guard.revoke_biometric_unlock(&slot_id)?;
        Ok(())
    }

    pub fn rotate_master_password(
        &self,
        current_password: String,
        secret_key: String,
        new_password: String,
    ) -> Result<(), FfiVaultError> {
        let mut guard = self.lock_session()?;
        guard.rotate_master_password(&current_password, &secret_key, &new_password)?;
        Ok(())
    }

    pub fn list_vaults(&self) -> Result<Vec<FfiVaultSummary>, FfiVaultError> {
        let guard = self.lock_session()?;
        Ok(guard.list_vaults()?.into_iter().map(map_vault).collect())
    }

    pub fn create_vault(
        &self,
        name: String,
        description: String,
        icon: String,
    ) -> Result<FfiVaultSummary, FfiVaultError> {
        let mut guard = self.lock_session()?;
        Ok(map_vault(guard.create_vault(&name, &description, &icon)?))
    }

    pub fn list_items(
        &self,
        vault_id: Option<String>,
        category: Option<String>,
        search_query: Option<String>,
        include_deleted: bool,
    ) -> Result<Vec<FfiItemSummary>, FfiVaultError> {
        let guard = self.lock_session()?;
        let cat = category.as_deref().map(ItemCategory::from_str_lossy);
        let items = guard.list_items(
            vault_id.as_deref(),
            cat,
            search_query.as_deref(),
            include_deleted,
        )?;
        Ok(items.into_iter().map(map_item_summary).collect())
    }

    pub fn create_login_item(
        &self,
        input: FfiLoginItemInput,
    ) -> Result<FfiItemSummary, FfiVaultError> {
        let mut guard = self.lock_session()?;
        let (overview, details) = Self::build_login_models(input);
        let summary = guard.create_item(&overview.0, overview.1, details)?;
        Ok(map_item_summary(summary))
    }

    pub fn update_login_item(
        &self,
        item_id: String,
        input: FfiLoginItemInput,
    ) -> Result<FfiItemSummary, FfiVaultError> {
        let mut guard = self.lock_session()?;
        let (overview, details) = Self::build_login_models(input);
        let summary = guard.update_item(&item_id, overview.1, details)?;
        Ok(map_item_summary(summary))
    }

    pub fn create_secure_note(
        &self,
        vault_id: String,
        title: String,
        notes: String,
        tags: Vec<String>,
    ) -> Result<FfiItemSummary, FfiVaultError> {
        let mut guard = self.lock_session()?;
        let overview = ItemOverview {
            title,
            subtitle: "Secure Note".to_string(),
            category: ItemCategory::SecureNote,
            urls: vec![],
            app_identifiers: vec![],
            tags,
            favorite: false,
            has_totp: false,
        };
        let details = ItemDetails::secure_note(notes);
        Ok(map_item_summary(
            guard.create_item(&vault_id, overview, details)?,
        ))
    }

    pub fn get_item_detail(&self, item_id: String) -> Result<FfiItemDetail, FfiVaultError> {
        let guard = self.lock_session()?;
        let full = guard.get_item_details(&item_id)?;
        let history = full
            .details
            .password_history
            .iter()
            .map(|h| FfiPasswordHistoryEntry {
                password: h.password.clone(),
                replaced_at: h.replaced_at,
            })
            .collect();
        Ok(FfiItemDetail {
            summary: map_item_summary(full.summary),
            username: full.details.username.clone(),
            password: full.details.password.clone(),
            totp_uri: full.details.totp_uri.clone(),
            notes: full.details.notes.clone(),
            password_history: history,
        })
    }

    pub fn get_item_totp(
        &self,
        item_id: String,
        unix_timestamp_secs: u64,
    ) -> Result<FfiTotpCode, FfiVaultError> {
        let guard = self.lock_session()?;
        let totp = guard.get_item_totp(&item_id, unix_timestamp_secs)?;
        Ok(FfiTotpCode {
            code: totp.code,
            period: totp.period,
            remaining_seconds: totp.remaining_seconds,
        })
    }

    pub fn soft_delete_item(&self, item_id: String) -> Result<(), FfiVaultError> {
        let mut guard = self.lock_session()?;
        guard.soft_delete_item(&item_id)?;
        Ok(())
    }

    pub fn restore_item(&self, item_id: String) -> Result<(), FfiVaultError> {
        let mut guard = self.lock_session()?;
        guard.restore_item(&item_id)?;
        Ok(())
    }

    pub fn autofill_candidates(
        &self,
        target_url: Option<String>,
        target_app_id: Option<String>,
    ) -> Result<Vec<FfiAutoFillCandidate>, FfiVaultError> {
        let guard = self.lock_session()?;
        let matches = guard.autofill_candidates(target_url.as_deref(), target_app_id.as_deref())?;
        Ok(matches
            .into_iter()
            .map(|c| FfiAutoFillCandidate {
                item: map_item_summary(c.item),
                score: c.score,
                matched_target: c.matched_target,
            })
            .collect())
    }

    pub fn resolve_autofill_credential(
        &self,
        item_id: String,
        unix_timestamp_secs: u64,
    ) -> Result<FfiResolvedCredential, FfiVaultError> {
        let guard = self.lock_session()?;
        let cred = guard.resolve_autofill_credential(&item_id, unix_timestamp_secs)?;
        Ok(FfiResolvedCredential {
            item_id: cred.item_id,
            title: cred.title,
            username: cred.username,
            password: cred.password,
            totp_code: cred.totp.map(|t| t.code),
        })
    }

    pub fn run_watchtower(&self, now_unix_secs: i64) -> Result<FfiWatchtowerReport, FfiVaultError> {
        let guard = self.lock_session()?;
        let r = guard.run_watchtower(now_unix_secs)?;
        Ok(FfiWatchtowerReport {
            total_items_scanned: r.total_items_scanned as u32,
            overall_score: r.overall_score,
            weak_password_count: r.weak_password_count as u32,
            reused_password_count: r.reused_password_count as u32,
            missing_2fa_count: r.missing_2fa_count as u32,
            findings: r
                .findings
                .into_iter()
                .map(|f| FfiWatchtowerFinding {
                    item_id: f.item_id,
                    item_title: f.item_title,
                    kind: format!("{:?}", f.kind),
                    severity: format!("{:?}", f.severity),
                    message: f.message,
                })
                .collect(),
        })
    }

    pub fn import_1pux(&self, archive_path: String) -> Result<FfiImportStats, FfiVaultError> {
        let mut guard = self.lock_session()?;
        let (vaults_created, items_imported) = guard.import_1pux(archive_path)?;
        Ok(FfiImportStats {
            vaults_created: vaults_created as u32,
            items_imported: items_imported as u32,
        })
    }

    pub fn export_account_bootstrap_json(&self) -> Result<String, FfiVaultError> {
        let guard = self.lock_session()?;
        let record = guard.export_account_bootstrap()?;
        serde_json::to_string(&record).map_err(|e| FfiVaultError::OperationFailed {
            message: e.to_string(),
        })
    }

    pub fn bootstrap_from_remote_json(&self, bootstrap_json: String) -> Result<(), FfiVaultError> {
        let record: AccountBootstrapRecord =
            serde_json::from_str(&bootstrap_json).map_err(|e| FfiVaultError::OperationFailed {
                message: e.to_string(),
            })?;
        let mut guard = self.lock_session()?;
        guard.bootstrap_from_remote(&record)?;
        Ok(())
    }

    pub fn export_sync_delta_json(&self) -> Result<String, FfiVaultError> {
        let guard = self.lock_session()?;
        let bundle = guard.export_sync_delta()?;
        serde_json::to_string(&bundle).map_err(|e| FfiVaultError::OperationFailed {
            message: e.to_string(),
        })
    }

    pub fn acknowledge_sync_pushed_json(&self, delta_json: String) -> Result<(), FfiVaultError> {
        let bundle: SyncDeltaBundle =
            serde_json::from_str(&delta_json).map_err(|e| FfiVaultError::OperationFailed {
                message: e.to_string(),
            })?;
        let guard = self.lock_session()?;
        guard.acknowledge_sync_pushed(&bundle)?;
        Ok(())
    }

    pub fn apply_sync_delta_json(&self, delta_json: String) -> Result<FfiSyncStats, FfiVaultError> {
        let bundle: SyncDeltaBundle =
            serde_json::from_str(&delta_json).map_err(|e| FfiVaultError::OperationFailed {
                message: e.to_string(),
            })?;
        let mut guard = self.lock_session()?;
        let stats = guard.apply_sync_delta(&bundle)?;
        Ok(FfiSyncStats {
            vaults_upserted: stats.vaults_upserted as u32,
            items_upserted: stats.items_upserted as u32,
            conflicts_archived: stats.conflicts_archived as u32,
        })
    }
}

impl OneVaultClient {
    fn lock_session(&self) -> Result<std::sync::MutexGuard<'_, VaultSession>, FfiVaultError> {
        self.inner
            .lock()
            .map_err(|_| FfiVaultError::OperationFailed {
                message: "mutex poisoned".to_string(),
            })
    }

    fn build_login_models(input: FfiLoginItemInput) -> ((String, ItemOverview), ItemDetails) {
        let has_totp = input
            .totp_uri
            .as_ref()
            .is_some_and(|s| !s.trim().is_empty());
        let overview = ItemOverview {
            title: input.title,
            subtitle: input.username.clone(),
            category: ItemCategory::Login,
            urls: input.urls,
            app_identifiers: input.app_identifiers,
            tags: input.tags,
            favorite: input.favorite,
            has_totp,
        };
        let details = ItemDetails::login(
            Some(input.username),
            Some(input.password),
            input.totp_uri,
            input.notes,
        );
        ((input.vault_id, overview), details)
    }
}

#[uniffi::export]
pub fn ffi_generate_password(
    length: u32,
    uppercase: bool,
    lowercase: bool,
    digits: bool,
    symbols: bool,
) -> Result<FfiGeneratedSecret, FfiVaultError> {
    let secret = generate_password(&PasswordPolicy {
        length: length as usize,
        uppercase,
        lowercase,
        digits,
        symbols,
        avoid_ambiguous: true,
    })?;
    Ok(FfiGeneratedSecret {
        value: secret.value,
        entropy_bits: secret.entropy_bits,
        strength_label: format!("{:?}", secret.strength),
    })
}

#[uniffi::export]
pub fn ffi_generate_passphrase(
    word_count: u32,
    separator: String,
    capitalize: bool,
    include_number: bool,
) -> Result<FfiGeneratedSecret, FfiVaultError> {
    let secret = generate_passphrase(&PassphrasePolicy {
        word_count: word_count as usize,
        separator,
        capitalize,
        include_number,
    })?;
    Ok(FfiGeneratedSecret {
        value: secret.value,
        entropy_bits: secret.entropy_bits,
        strength_label: format!("{:?}", secret.strength),
    })
}

#[uniffi::export]
pub fn ffi_hibp_prefix(password: String) -> FfiHibpQuery {
    let (prefix_5, suffix_35) = hibp_k_anonymity_hash(&password);
    FfiHibpQuery {
        prefix_5,
        suffix_35,
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn test_ffi_client_end_to_end_and_sync_json() {
        let mac = OneVaultClient::open_in_memory().unwrap();
        assert!(!mac.is_initialized().unwrap());

        let init = mac
            .initialize_account("ffi@example.com".into(), "FfiMaster#2026!".into())
            .unwrap();
        assert!(mac.is_initialized().unwrap());
        assert!(mac.is_unlocked().unwrap());

        let gen = ffi_generate_password(22, true, true, true, true).unwrap();
        assert_eq!(gen.value.len(), 22);

        let item = mac
            .create_login_item(FfiLoginItemInput {
                vault_id: init.default_vault.id.clone(),
                title: "Apple Developer".into(),
                username: "dev@example.com".into(),
                password: gen.value.clone(),
                totp_uri: Some("JBSWY3DPEHPK3PXP".into()),
                urls: vec!["https://developer.apple.com".into()],
                app_identifiers: vec!["com.apple.developer".into()],
                notes: "Xcode signing account".into(),
                tags: vec!["apple".into()],
                favorite: true,
            })
            .unwrap();

        let bio_key = mac
            .enroll_biometric_unlock("apple-secure-enclave-v1".into())
            .unwrap();
        assert_eq!(bio_key.len(), 32);

        mac.lock().unwrap();
        assert!(!mac.is_unlocked().unwrap());
        mac.unlock_with_biometric("apple-secure-enclave-v1".into(), bio_key)
            .unwrap();
        assert!(mac.is_unlocked().unwrap());

        // AutoFill matching & resolution through FFI
        let candidates = mac
            .autofill_candidates(Some("https://appstoreconnect.apple.com".into()), None)
            .unwrap();
        assert_eq!(candidates.len(), 1);
        let cred = mac
            .resolve_autofill_credential(item.id.clone(), 1_700_000_000)
            .unwrap();
        assert_eq!(cred.password, gen.value);
        assert_eq!(cred.totp_code.unwrap().len(), 6);

        // Watchtower audit & HIBP prefix
        let report = mac.run_watchtower(1_700_000_000).unwrap();
        assert_eq!(report.total_items_scanned, 1);
        assert_eq!(report.weak_password_count, 0);
        assert_eq!(ffi_hibp_prefix("password".into()).prefix_5, "5BAA6");

        // CloudKit JSON bootstrap + delta sync to secondary iOS client
        let bootstrap_json = mac.export_account_bootstrap_json().unwrap();
        let delta_json = mac.export_sync_delta_json().unwrap();
        mac.acknowledge_sync_pushed_json(delta_json.clone())
            .unwrap();

        let iphone = OneVaultClient::open_in_memory().unwrap();
        iphone.bootstrap_from_remote_json(bootstrap_json).unwrap();
        let sync_stats = iphone.apply_sync_delta_json(delta_json).unwrap();
        assert_eq!(sync_stats.vaults_upserted, 1);
        assert_eq!(sync_stats.items_upserted, 1);

        iphone
            .unlock("FfiMaster#2026!".into(), init.secret_key)
            .unwrap();
        let synced_detail = iphone.get_item_detail(item.id).unwrap();
        assert_eq!(synced_detail.password.as_deref(), Some(gen.value.as_str()));
    }
}
