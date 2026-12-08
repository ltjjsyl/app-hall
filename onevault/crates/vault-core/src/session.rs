use chrono::Utc;
use serde::{Deserialize, Serialize};
use std::collections::HashMap;
use std::path::Path;
use uuid::Uuid;

use crate::autofill::matcher::{match_autofill_candidates, AutoFillCandidate};
use crate::crypto::aead::{aad, decrypt_aead, encrypt_aead};
use crate::crypto::kdf::{KdfParams, MasterUnlockKey};
use crate::crypto::key_hierarchy::{
    unwrap_muk_from_biometrics, wrap_muk_for_biometrics, UserKeyPair, VaultKey,
};
use crate::crypto::secret_key::SecretKey;
use crate::error::{VaultError, VaultResult};
use crate::importer::onepux::parse_1pux_archive;
use crate::models::item::{
    DecryptedItem, ItemCategory, ItemDetails, ItemHistoryRecord, ItemOverview, ItemSummary,
    PasswordHistoryEntry,
};
use crate::models::vault::{VaultMetadata, VaultSummary};
use crate::storage::sqlite::{
    SqliteStore, StoredAccountHeader, StoredHistoryRow, StoredItemRow, StoredVaultRow,
};
use crate::sync::engine::{
    apply_remote_delta, export_account_bootstrap, export_dirty_delta, export_full_snapshot,
    import_account_bootstrap, AccountBootstrapRecord, SyncDeltaBundle, SyncMergeStats,
};
use crate::totp::{generate_totp_code, TotpCode};
use crate::watchtower::{run_watchtower_audit, WatchtowerReport};

/// Returned once during initial vault creation to build the user's Emergency Kit.
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct InitializationBundle {
    pub account_id: String,
    pub email: String,
    /// Formatted 128-bit Secret Key (`A3-XXXXXXXX-...`) — MUST be saved by user & stored in local Keychain.
    pub secret_key: String,
    pub default_vault: VaultSummary,
}

/// Resolved credential payload returned to macOS / iOS `ASCredentialProviderExtension` upon user selection.
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct ResolvedAutoFillCredential {
    pub item_id: String,
    pub title: String,
    pub username: String,
    pub password: String,
    pub totp: Option<TotpCode>,
}

struct UnlockedState {
    account_id: String,
    muk: MasterUnlockKey,
    user_keys: UserKeyPair,
    vault_keys: HashMap<String, VaultKey>,
    vault_summaries: Vec<VaultSummary>,
    overview_cache: Vec<ItemSummary>,
}

/// Core stateful engine managing vault lock state, cryptographic keys in memory, SQLite persistence,
/// AutoFill matching, Watchtower auditing, and multi-device zero-knowledge synchronization.
pub struct VaultSession {
    store: SqliteStore,
    unlocked: Option<UnlockedState>,
}

impl VaultSession {
    pub fn open(db_path: impl AsRef<Path>) -> VaultResult<Self> {
        let store = SqliteStore::open(db_path)?;
        Ok(Self {
            store,
            unlocked: None,
        })
    }

    pub fn open_in_memory() -> VaultResult<Self> {
        let store = SqliteStore::open_in_memory()?;
        Ok(Self {
            store,
            unlocked: None,
        })
    }

    pub fn is_initialized(&self) -> VaultResult<bool> {
        Ok(self.store.get_account_header()?.is_some())
    }

    pub fn is_unlocked(&self) -> bool {
        self.unlocked.is_some()
    }

    pub fn account_email(&self) -> VaultResult<Option<String>> {
        Ok(self.store.get_account_header()?.map(|h| h.email))
    }

    /// Immediately locks the vault and wipes `MUK`, `UserKeyPair`, all `VaultKey`s,
    /// and cached `ItemOverview`s from memory.
    pub fn lock(&mut self) {
        self.unlocked = None;
    }

    /// Initializes a brand-new zero-knowledge account, creates a default "Personal" vault,
    /// and transitions into the `Unlocked` state.
    pub fn initialize_account(
        &mut self,
        email: &str,
        master_password: &str,
        kdf_params: KdfParams,
    ) -> VaultResult<InitializationBundle> {
        if self.is_initialized()? {
            return Err(VaultError::AlreadyInitialized);
        }
        let trimmed_email = email.trim();
        if trimmed_email.is_empty() {
            return Err(VaultError::ValidationError(
                "account email cannot be empty".to_string(),
            ));
        }

        let now = Utc::now().timestamp();
        let account_id = Uuid::new_v4().to_string();
        let secret_key = SecretKey::generate();
        let formatted_sk = secret_key.format();
        let salt = MasterUnlockKey::generate_salt();

        let muk = MasterUnlockKey::derive_2skd(
            master_password,
            &secret_key,
            &salt,
            &account_id,
            kdf_params,
        )?;

        let user_keys = UserKeyPair::generate();
        let encrypted_private_key = user_keys.encrypt_private_key(&muk, &account_id)?;

        self.store.insert_account_header(&StoredAccountHeader {
            account_id: account_id.clone(),
            email: trimmed_email.to_string(),
            salt: salt.to_vec(),
            kdf_params,
            public_key: *user_keys.public_key_bytes(),
            encrypted_private_key,
            created_at: now,
        })?;

        self.unlocked = Some(UnlockedState {
            account_id: account_id.clone(),
            muk,
            user_keys,
            vault_keys: HashMap::new(),
            vault_summaries: Vec::new(),
            overview_cache: Vec::new(),
        });

        let default_vault = self.create_vault(
            "Personal",
            "Default personal zero-knowledge vault",
            "lock.shield.fill",
        )?;

        Ok(InitializationBundle {
            account_id,
            email: trimmed_email.to_string(),
            secret_key: formatted_sk,
            default_vault,
        })
    }

    /// Bootstraps an uninitialized secondary device (e.g., iPhone) using the encrypted account header
    /// pulled from CloudKit Private DB. The vault remains `Locked` until the user authenticates
    /// with Master Password + Secret Key.
    pub fn bootstrap_from_remote(&mut self, record: &AccountBootstrapRecord) -> VaultResult<()> {
        import_account_bootstrap(&self.store, record)
    }

    /// Unlocks the vault using Master Password + formatted Secret Key (2SKD).
    pub fn unlock(&mut self, master_password: &str, secret_key_str: &str) -> VaultResult<()> {
        let header = self
            .store
            .get_account_header()?
            .ok_or(VaultError::NotInitialized)?;
        let secret_key = SecretKey::parse(secret_key_str)?;

        let muk = MasterUnlockKey::derive_2skd(
            master_password,
            &secret_key,
            &header.salt,
            &header.account_id,
            header.kdf_params,
        )?;

        self.activate_unlocked_state(&header.account_id, muk, &header.encrypted_private_key)
    }

    /// Enrolls a biometric unlock slot (Touch ID / Face ID).
    /// Returns a 32-byte hardware wrapping key that the Swift host stores in Secure Enclave Keychain
    /// with `.biometryCurrentSet` access control.
    pub fn enroll_biometric_unlock(&self, slot_id: &str) -> VaultResult<[u8; 32]> {
        let state = self.require_unlocked()?;
        let (bio_key, encrypted_muk) =
            wrap_muk_for_biometrics(&state.muk, &state.account_id, slot_id)?;
        self.store.upsert_biometric_slot(
            slot_id,
            &state.account_id,
            &encrypted_muk,
            Utc::now().timestamp(),
        )?;
        Ok(*bio_key)
    }

    /// Unlocks the vault in < 5ms and < 5MB RAM using the 32-byte key released by Apple Keychain
    /// after Face ID / Touch ID verification (bypasses Argon2id inside iOS AutoFill Extension).
    pub fn unlock_with_biometric(
        &mut self,
        slot_id: &str,
        biometric_key: &[u8; 32],
    ) -> VaultResult<()> {
        let header = self
            .store
            .get_account_header()?
            .ok_or(VaultError::NotInitialized)?;
        let (slot_acc_id, encrypted_muk) = self
            .store
            .get_biometric_slot(slot_id)?
            .ok_or(VaultError::AuthenticationFailed)?;

        if slot_acc_id != header.account_id {
            return Err(VaultError::AuthenticationFailed);
        }

        let muk =
            unwrap_muk_from_biometrics(biometric_key, &header.account_id, slot_id, &encrypted_muk)?;
        self.activate_unlocked_state(&header.account_id, muk, &header.encrypted_private_key)
    }

    pub fn revoke_biometric_unlock(&self, slot_id: &str) -> VaultResult<()> {
        self.store.delete_biometric_slot(slot_id)
    }

    /// O(1) Master Password rotation: verifies current credentials, derives a new `MUK`,
    /// re-encrypts ONLY the 32-byte X25519 private key, and invalidates previous biometric wrappers.
    pub fn rotate_master_password(
        &mut self,
        current_master_password: &str,
        secret_key_str: &str,
        new_master_password: &str,
    ) -> VaultResult<()> {
        if new_master_password.is_empty() {
            return Err(VaultError::ValidationError(
                "new master password cannot be empty".to_string(),
            ));
        }
        let header = self
            .store
            .get_account_header()?
            .ok_or(VaultError::NotInitialized)?;
        let secret_key = SecretKey::parse(secret_key_str)?;

        let old_muk = MasterUnlockKey::derive_2skd(
            current_master_password,
            &secret_key,
            &header.salt,
            &header.account_id,
            header.kdf_params,
        )?;
        let user_keys = UserKeyPair::decrypt_private_key(
            &old_muk,
            &header.account_id,
            &header.encrypted_private_key,
        )?;

        let new_salt = MasterUnlockKey::generate_salt();
        let new_muk = MasterUnlockKey::derive_2skd(
            new_master_password,
            &secret_key,
            &new_salt,
            &header.account_id,
            header.kdf_params,
        )?;
        let new_encrypted_priv = user_keys.encrypt_private_key(&new_muk, &header.account_id)?;

        self.store.update_account_credentials(
            &header.account_id,
            &new_salt,
            header.kdf_params,
            &new_encrypted_priv,
        )?;

        self.activate_unlocked_state(&header.account_id, new_muk, &new_encrypted_priv)
    }

    /// Creates a new encrypted Vault with its own dedicated 256-bit `VaultKey` wrapped to the user's X25519 PublicKey.
    pub fn create_vault(
        &mut self,
        name: &str,
        description: &str,
        icon: &str,
    ) -> VaultResult<VaultSummary> {
        let state = self.require_unlocked()?;
        if name.trim().is_empty() {
            return Err(VaultError::ValidationError(
                "vault name cannot be empty".to_string(),
            ));
        }

        let vault_id = Uuid::new_v4().to_string();
        let vault_key = VaultKey::generate();
        let revision = 1i64;
        let now = Utc::now().timestamp();

        let wrapped_vault_key = UserKeyPair::wrap_vault_key_for_recipient(
            state.user_keys.public_key_bytes(),
            &vault_id,
            &vault_key,
        )?;

        let meta = VaultMetadata {
            name: name.trim().to_string(),
            description: description.trim().to_string(),
            icon: if icon.trim().is_empty() {
                "folder.fill".to_string()
            } else {
                icon.trim().to_string()
            },
        };
        let meta_bytes = serde_json::to_vec(&meta)?;
        let metadata_ciphertext = encrypt_aead(
            vault_key.as_bytes(),
            &meta_bytes,
            &aad::vault_metadata(&vault_id, revision),
        )?;

        self.store.upsert_vault(&StoredVaultRow {
            id: vault_id.clone(),
            wrapped_vault_key,
            metadata_ciphertext,
            revision,
            created_at: now,
            updated_at: now,
            dirty: true,
        })?;

        let summary = VaultSummary {
            id: vault_id.clone(),
            name: meta.name,
            description: meta.description,
            icon: meta.icon,
            revision,
            created_at: now,
            updated_at: now,
        };

        let state_mut = self.require_unlocked_mut()?;
        state_mut.vault_keys.insert(vault_id, vault_key);
        state_mut.vault_summaries.push(summary.clone());

        Ok(summary)
    }

    pub fn list_vaults(&self) -> VaultResult<Vec<VaultSummary>> {
        Ok(self.require_unlocked()?.vault_summaries.clone())
    }

    /// Creates a new item, encrypting `ItemOverview` and `ItemDetails` into separate AEAD blobs.
    pub fn create_item(
        &mut self,
        vault_id: &str,
        mut overview: ItemOverview,
        mut details: ItemDetails,
    ) -> VaultResult<ItemSummary> {
        self.create_item_at(
            vault_id,
            &mut overview,
            &mut details,
            Utc::now().timestamp(),
        )
    }

    pub fn create_item_at(
        &mut self,
        vault_id: &str,
        overview: &mut ItemOverview,
        details: &mut ItemDetails,
        timestamp: i64,
    ) -> VaultResult<ItemSummary> {
        let state = self.require_unlocked()?;
        let vault_key = state
            .vault_keys
            .get(vault_id)
            .ok_or_else(|| VaultError::NotFound(format!("vault {vault_id}")))?;

        if overview.title.trim().is_empty() {
            return Err(VaultError::ValidationError(
                "item title cannot be empty".to_string(),
            ));
        }

        overview.has_totp = details
            .totp_uri
            .as_ref()
            .is_some_and(|s| !s.trim().is_empty());
        if details.password.is_some() && details.password_updated_at.is_none() {
            details.password_updated_at = Some(timestamp);
        }

        let item_id = Uuid::new_v4().to_string();
        let revision = 1i64;

        let ov_json = zeroize::Zeroizing::new(serde_json::to_vec(overview)?);
        let dt_json = zeroize::Zeroizing::new(serde_json::to_vec(details)?);

        let overview_ciphertext = encrypt_aead(
            vault_key.as_bytes(),
            &ov_json,
            &aad::item_overview(vault_id, &item_id, revision),
        )?;
        let details_ciphertext = encrypt_aead(
            vault_key.as_bytes(),
            &dt_json,
            &aad::item_details(vault_id, &item_id, revision),
        )?;

        self.store.upsert_item(&StoredItemRow {
            id: item_id.clone(),
            vault_id: vault_id.to_string(),
            overview_ciphertext,
            details_ciphertext,
            revision,
            created_at: timestamp,
            updated_at: timestamp,
            deleted_at: None,
            dirty: true,
        })?;

        let summary = ItemSummary {
            id: item_id,
            vault_id: vault_id.to_string(),
            overview: overview.clone(),
            revision,
            created_at: timestamp,
            updated_at: timestamp,
            deleted_at: None,
        };

        self.require_unlocked_mut()?
            .overview_cache
            .insert(0, summary.clone());
        Ok(summary)
    }

    /// Updates an existing item:
    /// 1. Archives the previous encrypted revision into `item_history`.
    /// 2. Appends the previous password into `details.password_history` if changed.
    /// 3. Increments `revision` and re-encrypts Overview and Details with new revision AAD.
    pub fn update_item(
        &mut self,
        item_id: &str,
        mut overview: ItemOverview,
        mut details: ItemDetails,
    ) -> VaultResult<ItemSummary> {
        self.update_item_at(item_id, &mut overview, &mut details, Utc::now().timestamp())
    }

    pub fn update_item_at(
        &mut self,
        item_id: &str,
        overview: &mut ItemOverview,
        details: &mut ItemDetails,
        timestamp: i64,
    ) -> VaultResult<ItemSummary> {
        let existing_row = self
            .store
            .get_item_row(item_id)?
            .ok_or_else(|| VaultError::NotFound(format!("item {item_id}")))?;
        let previous_decrypted = self.get_item_details(item_id)?;

        // Preserve password history automatically when password changes
        let mut merged_history = previous_decrypted.details.password_history.clone();
        if let Some(ref old_pw) = previous_decrypted.details.password {
            if !old_pw.is_empty() && details.password.as_ref() != Some(old_pw) {
                merged_history.insert(
                    0,
                    PasswordHistoryEntry {
                        password: old_pw.clone(),
                        replaced_at: timestamp,
                    },
                );
                merged_history.truncate(20);
                details.password_updated_at = Some(timestamp);
            } else {
                details.password_updated_at = previous_decrypted.details.password_updated_at;
            }
        }
        if details.password_history.is_empty() {
            details.password_history = merged_history;
        }

        overview.has_totp = details
            .totp_uri
            .as_ref()
            .is_some_and(|s| !s.trim().is_empty());

        let state = self.require_unlocked()?;
        let vault_key = state
            .vault_keys
            .get(&existing_row.vault_id)
            .ok_or_else(|| VaultError::NotFound(format!("vault {}", existing_row.vault_id)))?;

        // Archive previous ciphertext snapshot into item_history
        self.store.insert_history_row(&StoredHistoryRow {
            history_id: Uuid::new_v4().to_string(),
            item_id: existing_row.id.clone(),
            vault_id: existing_row.vault_id.clone(),
            revision: existing_row.revision,
            reason: "local_update".to_string(),
            overview_ciphertext: existing_row.overview_ciphertext,
            details_ciphertext: existing_row.details_ciphertext,
            archived_at: timestamp,
        })?;

        let new_revision = existing_row.revision + 1;
        let ov_json = zeroize::Zeroizing::new(serde_json::to_vec(overview)?);
        let dt_json = zeroize::Zeroizing::new(serde_json::to_vec(details)?);

        let overview_ciphertext = encrypt_aead(
            vault_key.as_bytes(),
            &ov_json,
            &aad::item_overview(&existing_row.vault_id, item_id, new_revision),
        )?;
        let details_ciphertext = encrypt_aead(
            vault_key.as_bytes(),
            &dt_json,
            &aad::item_details(&existing_row.vault_id, item_id, new_revision),
        )?;

        self.store.upsert_item(&StoredItemRow {
            id: existing_row.id.clone(),
            vault_id: existing_row.vault_id.clone(),
            overview_ciphertext,
            details_ciphertext,
            revision: new_revision,
            created_at: existing_row.created_at,
            updated_at: timestamp,
            deleted_at: existing_row.deleted_at,
            dirty: true,
        })?;

        let summary = ItemSummary {
            id: existing_row.id,
            vault_id: existing_row.vault_id,
            overview: overview.clone(),
            revision: new_revision,
            created_at: existing_row.created_at,
            updated_at: timestamp,
            deleted_at: existing_row.deleted_at,
        };

        let cache = &mut self.require_unlocked_mut()?.overview_cache;
        if let Some(slot) = cache.iter_mut().find(|i| i.id == item_id) {
            *slot = summary.clone();
        } else {
            cache.insert(0, summary.clone());
        }

        Ok(summary)
    }

    pub fn soft_delete_item(&mut self, item_id: &str) -> VaultResult<()> {
        self.set_item_deleted_state(item_id, Some(Utc::now().timestamp()))
    }

    pub fn restore_item(&mut self, item_id: &str) -> VaultResult<()> {
        self.set_item_deleted_state(item_id, None)
    }

    fn set_item_deleted_state(
        &mut self,
        item_id: &str,
        deleted_at: Option<i64>,
    ) -> VaultResult<()> {
        let mut row = self
            .store
            .get_item_row(item_id)?
            .ok_or_else(|| VaultError::NotFound(format!("item {item_id}")))?;
        let current = self.get_item_details(item_id)?;
        let now = Utc::now().timestamp();
        let new_revision = row.revision + 1;

        let state = self.require_unlocked()?;
        let vault_key = state
            .vault_keys
            .get(&row.vault_id)
            .ok_or_else(|| VaultError::NotFound(format!("vault {}", row.vault_id)))?;

        let ov_json = zeroize::Zeroizing::new(serde_json::to_vec(&current.summary.overview)?);
        let dt_json = zeroize::Zeroizing::new(serde_json::to_vec(&current.details)?);

        row.overview_ciphertext = encrypt_aead(
            vault_key.as_bytes(),
            &ov_json,
            &aad::item_overview(&row.vault_id, item_id, new_revision),
        )?;
        row.details_ciphertext = encrypt_aead(
            vault_key.as_bytes(),
            &dt_json,
            &aad::item_details(&row.vault_id, item_id, new_revision),
        )?;
        row.revision = new_revision;
        row.updated_at = now;
        row.deleted_at = deleted_at;
        row.dirty = true;
        self.store.upsert_item(&row)?;

        if let Some(cached) = self
            .require_unlocked_mut()?
            .overview_cache
            .iter_mut()
            .find(|i| i.id == item_id)
        {
            cached.revision = new_revision;
            cached.updated_at = now;
            cached.deleted_at = deleted_at;
        }
        Ok(())
    }

    /// Searches and filters items purely over the decrypted `ItemOverview` cache in memory
    /// (zero `ItemDetails` passwords are decrypted during list rendering or instant search).
    pub fn list_items(
        &self,
        vault_id: Option<&str>,
        category: Option<ItemCategory>,
        search_query: Option<&str>,
        include_deleted: bool,
    ) -> VaultResult<Vec<ItemSummary>> {
        let state = self.require_unlocked()?;
        let normalized_q = search_query
            .map(|q| q.trim().to_ascii_lowercase())
            .filter(|q| !q.is_empty());

        let results = state
            .overview_cache
            .iter()
            .filter(|item| {
                if !include_deleted && item.deleted_at.is_some() {
                    return false;
                }
                if let Some(vid) = vault_id {
                    if item.vault_id != vid {
                        return false;
                    }
                }
                if let Some(cat) = category {
                    if item.overview.category != cat {
                        return false;
                    }
                }
                if let Some(ref q) = normalized_q {
                    let hay_title = item.overview.title.to_ascii_lowercase();
                    let hay_sub = item.overview.subtitle.to_ascii_lowercase();
                    let matches_url = item
                        .overview
                        .urls
                        .iter()
                        .any(|u| u.to_ascii_lowercase().contains(q));
                    let matches_tag = item
                        .overview
                        .tags
                        .iter()
                        .any(|t| t.to_ascii_lowercase().contains(q));
                    if !hay_title.contains(q)
                        && !hay_sub.contains(q)
                        && !matches_url
                        && !matches_tag
                    {
                        return false;
                    }
                }
                true
            })
            .cloned()
            .collect();

        Ok(results)
    }

    /// On-demand decryption of a single item's sensitive `ItemDetails` from SQLite.
    pub fn get_item_details(&self, item_id: &str) -> VaultResult<DecryptedItem> {
        let state = self.require_unlocked()?;
        let row = self
            .store
            .get_item_row(item_id)?
            .ok_or_else(|| VaultError::NotFound(format!("item {item_id}")))?;
        let vault_key = state
            .vault_keys
            .get(&row.vault_id)
            .ok_or_else(|| VaultError::NotFound(format!("vault {}", row.vault_id)))?;

        let ov_plain = decrypt_aead(
            vault_key.as_bytes(),
            &row.overview_ciphertext,
            &aad::item_overview(&row.vault_id, &row.id, row.revision),
        )?;
        let dt_plain = decrypt_aead(
            vault_key.as_bytes(),
            &row.details_ciphertext,
            &aad::item_details(&row.vault_id, &row.id, row.revision),
        )?;

        let overview: ItemOverview = serde_json::from_slice(&ov_plain)?;
        let details: ItemDetails = serde_json::from_slice(&dt_plain)?;

        Ok(DecryptedItem {
            summary: ItemSummary {
                id: row.id,
                vault_id: row.vault_id,
                overview,
                revision: row.revision,
                created_at: row.created_at,
                updated_at: row.updated_at,
                deleted_at: row.deleted_at,
            },
            details,
        })
    }

    /// Decrypts archived history versions of an item (including local edits & multi-device sync conflicts).
    pub fn get_item_history(&self, item_id: &str) -> VaultResult<Vec<ItemHistoryRecord>> {
        let state = self.require_unlocked()?;
        let rows = self.store.list_history_rows(item_id)?;
        let mut records = Vec::with_capacity(rows.len());

        for row in rows {
            let vault_key = state
                .vault_keys
                .get(&row.vault_id)
                .ok_or_else(|| VaultError::NotFound(format!("vault {}", row.vault_id)))?;
            let ov_plain = decrypt_aead(
                vault_key.as_bytes(),
                &row.overview_ciphertext,
                &aad::item_overview(&row.vault_id, &row.item_id, row.revision),
            )?;
            let dt_plain = decrypt_aead(
                vault_key.as_bytes(),
                &row.details_ciphertext,
                &aad::item_details(&row.vault_id, &row.item_id, row.revision),
            )?;

            records.push(ItemHistoryRecord {
                history_id: row.history_id,
                item_id: row.item_id,
                vault_id: row.vault_id,
                revision: row.revision,
                reason: row.reason,
                archived_at: row.archived_at,
                overview: serde_json::from_slice(&ov_plain)?,
                details: serde_json::from_slice(&dt_plain)?,
            });
        }
        Ok(records)
    }

    /// Computes the live RFC 6238 TOTP code for an item at `unix_timestamp_secs`, immediately
    /// wiping `ItemDetails` afterwards.
    pub fn get_item_totp(&self, item_id: &str, unix_timestamp_secs: u64) -> VaultResult<TotpCode> {
        let item = self.get_item_details(item_id)?;
        let uri =
            item.details.totp_uri.as_deref().ok_or_else(|| {
                VaultError::InvalidTotp("item has no TOTP configured".to_string())
            })?;
        generate_totp_code(uri, unix_timestamp_secs)
    }

    /// Ranks AutoFill candidates for macOS / iOS `ASCredentialProviderExtension` without decrypting `ItemDetails`.
    pub fn autofill_candidates(
        &self,
        target_url: Option<&str>,
        target_app_id: Option<&str>,
    ) -> VaultResult<Vec<AutoFillCandidate>> {
        let state = self.require_unlocked()?;
        Ok(match_autofill_candidates(
            &state.overview_cache,
            target_url,
            target_app_id,
        ))
    }

    /// Resolves a single selected AutoFill item into `(username, password, optional_totp)`.
    pub fn resolve_autofill_credential(
        &self,
        item_id: &str,
        unix_timestamp_secs: u64,
    ) -> VaultResult<ResolvedAutoFillCredential> {
        let decrypted = self.get_item_details(item_id)?;
        let totp = decrypted
            .details
            .totp_uri
            .as_deref()
            .filter(|s| !s.trim().is_empty())
            .and_then(|uri| generate_totp_code(uri, unix_timestamp_secs).ok());

        Ok(ResolvedAutoFillCredential {
            item_id: decrypted.summary.id,
            title: decrypted.summary.overview.title,
            username: decrypted.details.username.clone().unwrap_or_default(),
            password: decrypted.details.password.clone().unwrap_or_default(),
            totp,
        })
    }

    /// Runs a comprehensive local Watchtower security audit across active items.
    pub fn run_watchtower(&self, now_unix_secs: i64) -> VaultResult<WatchtowerReport> {
        let summaries = self.list_items(None, None, None, false)?;
        let mut decrypted_items = Vec::with_capacity(summaries.len());
        for s in summaries {
            decrypted_items.push(self.get_item_details(&s.id)?);
        }
        Ok(run_watchtower_audit(&decrypted_items, now_unix_secs))
    }

    /// Imports vaults and items from a 1Password 8 `.1pux` export archive into encrypted storage.
    pub fn import_1pux(&mut self, archive_path: impl AsRef<Path>) -> VaultResult<(usize, usize)> {
        self.require_unlocked()?;
        let bundles = parse_1pux_archive(archive_path)?;
        let mut vaults_created = 0usize;
        let mut items_imported = 0usize;

        for bundle in bundles {
            // Reuse existing vault with matching name or create a new encrypted vault
            let target_vault_id = if let Some(existing) = self
                .list_vaults()?
                .into_iter()
                .find(|v| v.name.eq_ignore_ascii_case(&bundle.vault_name))
            {
                existing.id
            } else {
                let created = self.create_vault(
                    &bundle.vault_name,
                    &bundle.vault_description,
                    "tray.full.fill",
                )?;
                vaults_created += 1;
                created.id
            };

            for (overview, details) in bundle.items {
                self.create_item(&target_vault_id, overview, details)?;
                items_imported += 1;
            }
        }

        Ok((vaults_created, items_imported))
    }

    pub fn export_account_bootstrap(&self) -> VaultResult<AccountBootstrapRecord> {
        export_account_bootstrap(&self.store)
    }

    pub fn export_sync_delta(&self) -> VaultResult<SyncDeltaBundle> {
        export_dirty_delta(&self.store)
    }

    pub fn export_full_sync_snapshot(&self) -> VaultResult<SyncDeltaBundle> {
        export_full_snapshot(&self.store)
    }

    pub fn acknowledge_sync_pushed(&self, bundle: &SyncDeltaBundle) -> VaultResult<()> {
        let vault_ids: Vec<String> = bundle.vaults.iter().map(|v| v.id.clone()).collect();
        let item_ids: Vec<String> = bundle.items.iter().map(|i| i.id.clone()).collect();
        self.store.clear_dirty_flags(&vault_ids, &item_ids)
    }

    /// Applies an incoming zero-knowledge sync delta (works whether the session is Locked or Unlocked!).
    /// If the session is currently `Unlocked`, automatically refreshes the in-memory `VaultKey` and `Overview` caches.
    pub fn apply_sync_delta(&mut self, bundle: &SyncDeltaBundle) -> VaultResult<SyncMergeStats> {
        let stats = apply_remote_delta(&self.store, bundle)?;
        if self.unlocked.is_some() {
            self.reload_unlocked_caches()?;
        }
        Ok(stats)
    }

    fn activate_unlocked_state(
        &mut self,
        account_id: &str,
        muk: MasterUnlockKey,
        encrypted_private_key: &[u8],
    ) -> VaultResult<()> {
        let user_keys = UserKeyPair::decrypt_private_key(&muk, account_id, encrypted_private_key)?;

        self.unlocked = Some(UnlockedState {
            account_id: account_id.to_string(),
            muk,
            user_keys,
            vault_keys: HashMap::new(),
            vault_summaries: Vec::new(),
            overview_cache: Vec::new(),
        });

        self.reload_unlocked_caches()
    }

    fn reload_unlocked_caches(&mut self) -> VaultResult<()> {
        let vault_rows = self.store.list_vault_rows()?;
        let item_rows = self.store.list_item_rows()?;

        let state = self.require_unlocked_mut()?;
        let mut vault_keys = HashMap::with_capacity(vault_rows.len());
        let mut vault_summaries = Vec::with_capacity(vault_rows.len());

        for row in vault_rows {
            let vk = state
                .user_keys
                .unwrap_vault_key(&row.id, &row.wrapped_vault_key)?;
            let meta_plain = decrypt_aead(
                vk.as_bytes(),
                &row.metadata_ciphertext,
                &aad::vault_metadata(&row.id, row.revision),
            )?;
            let meta: VaultMetadata = serde_json::from_slice(&meta_plain)?;

            vault_summaries.push(VaultSummary {
                id: row.id.clone(),
                name: meta.name,
                description: meta.description,
                icon: meta.icon,
                revision: row.revision,
                created_at: row.created_at,
                updated_at: row.updated_at,
            });
            vault_keys.insert(row.id, vk);
        }

        let mut overview_cache = Vec::with_capacity(item_rows.len());
        for row in item_rows {
            if let Some(vk) = vault_keys.get(&row.vault_id) {
                let ov_plain = decrypt_aead(
                    vk.as_bytes(),
                    &row.overview_ciphertext,
                    &aad::item_overview(&row.vault_id, &row.id, row.revision),
                )?;
                let overview: ItemOverview = serde_json::from_slice(&ov_plain)?;
                overview_cache.push(ItemSummary {
                    id: row.id,
                    vault_id: row.vault_id,
                    overview,
                    revision: row.revision,
                    created_at: row.created_at,
                    updated_at: row.updated_at,
                    deleted_at: row.deleted_at,
                });
            }
        }

        state.vault_keys = vault_keys;
        state.vault_summaries = vault_summaries;
        state.overview_cache = overview_cache;
        Ok(())
    }

    fn require_unlocked(&self) -> VaultResult<&UnlockedState> {
        self.unlocked.as_ref().ok_or(VaultError::VaultLocked)
    }

    fn require_unlocked_mut(&mut self) -> VaultResult<&mut UnlockedState> {
        self.unlocked.as_mut().ok_or(VaultError::VaultLocked)
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::io::Write;
    use tempfile::NamedTempFile;
    use zip::write::SimpleFileOptions;

    fn sample_login(title: &str, url: &str, user: &str, pw: &str) -> (ItemOverview, ItemDetails) {
        (
            ItemOverview {
                title: title.to_string(),
                subtitle: user.to_string(),
                category: ItemCategory::Login,
                urls: vec![url.to_string()],
                app_identifiers: vec!["com.github.ios".to_string()],
                tags: vec!["work".to_string()],
                favorite: true,
                has_totp: true,
            },
            ItemDetails::login(
                Some(user.to_string()),
                Some(pw.to_string()),
                Some(
                    "otpauth://totp/GitHub:alice?secret=JBSWY3DPEHPK3PXP&issuer=GitHub".to_string(),
                ),
                "Primary engineering account".to_string(),
            ),
        )
    }

    #[test]
    fn test_full_lifecycle_biometrics_autofill_rotation_and_zero_plaintext_disk() {
        let tmp = NamedTempFile::new().unwrap();
        let db_path = tmp.path().to_path_buf();

        let mut session = VaultSession::open(&db_path).unwrap();
        let init = session
            .initialize_account(
                "alice@example.com",
                "MasterPass#2026!",
                KdfParams::fast_test(),
            )
            .unwrap();
        let vault_id = init.default_vault.id.clone();

        let (ov, dt) = sample_login(
            "GitHub Enterprise",
            "https://github.com/login",
            "alice_dev",
            "UltraUniqueSecret$99182!",
        );
        let created = session.create_item(&vault_id, ov, dt).unwrap();

        // Update password -> verify history preservation
        let (ov2, dt2) = sample_login(
            "GitHub Enterprise",
            "https://github.com/login",
            "alice_dev",
            "RotatedSuperSecret$77412!",
        );
        session.update_item(&created.id, ov2, dt2).unwrap();
        let full = session.get_item_details(&created.id).unwrap();
        assert_eq!(full.summary.revision, 2);
        assert_eq!(full.details.password_history.len(), 1);
        assert_eq!(
            full.details.password_history[0].password,
            "UltraUniqueSecret$99182!"
        );

        // Enroll Touch ID biometric slot
        let bio_key = session.enroll_biometric_unlock("mac-touch-id").unwrap();
        session.lock();
        assert!(!session.is_unlocked());
        assert!(matches!(
            session.list_items(None, None, None, false),
            Err(VaultError::VaultLocked)
        ));

        // Wrong Secret Key or wrong Master Password MUST fail
        let other_sk = SecretKey::generate().format();
        assert!(matches!(
            session.unlock("MasterPass#2026!", &other_sk),
            Err(VaultError::AuthenticationFailed)
        ));
        assert!(matches!(
            session.unlock("WrongMasterPassword", &init.secret_key),
            Err(VaultError::AuthenticationFailed)
        ));

        // Biometric instant unlock works!
        session
            .unlock_with_biometric("mac-touch-id", &bio_key)
            .unwrap();
        assert!(session.is_unlocked());

        // AutoFill resolution returns username, rotated password, and 6-digit TOTP
        let candidates = session
            .autofill_candidates(Some("https://gist.github.com"), None)
            .unwrap();
        assert_eq!(candidates.len(), 1);
        let cred = session
            .resolve_autofill_credential(&candidates[0].item.id, 1_700_000_000)
            .unwrap();
        assert_eq!(cred.username, "alice_dev");
        assert_eq!(cred.password, "RotatedSuperSecret$77412!");
        assert_eq!(cred.totp.unwrap().code.len(), 6);

        // Rotate Master Password in O(1) -> invalidates old password & old biometric slot
        session
            .rotate_master_password(
                "MasterPass#2026!",
                &init.secret_key,
                "BrandNewMasterPass#2027!",
            )
            .unwrap();
        session.lock();
        assert!(session
            .unlock_with_biometric("mac-touch-id", &bio_key)
            .is_err());
        assert!(session
            .unlock("MasterPass#2026!", &init.secret_key)
            .is_err());
        session
            .unlock("BrandNewMasterPass#2027!", &init.secret_key)
            .unwrap();
        assert_eq!(
            session
                .get_item_details(&created.id)
                .unwrap()
                .details
                .password
                .as_deref(),
            Some("RotatedSuperSecret$77412!")
        );
        drop(session);

        // Raw disk inspection: ensure NO plaintext title, username, URL, or password exists in SQLite file!
        let raw_db_bytes = std::fs::read(&db_path).unwrap();
        let raw_lossy = String::from_utf8_lossy(&raw_db_bytes);
        for forbidden in [
            "GitHub Enterprise",
            "alice_dev",
            "UltraUniqueSecret$99182!",
            "RotatedSuperSecret$77412!",
            "JBSWY3DPEHPK3PXP",
        ] {
            assert!(
                !raw_lossy.contains(forbidden),
                "Plaintext secret leaked to SQLite file: {forbidden}"
            );
        }
    }

    #[test]
    fn test_mac_and_iphone_offline_concurrent_sync_convergence() {
        // Simulate Mac creating vault and syncing initial snapshot to iPhone via CloudKit
        let mut mac = VaultSession::open_in_memory().unwrap();
        let init = mac
            .initialize_account("sync@example.com", "SyncMaster#1", KdfParams::fast_test())
            .unwrap();
        let vault_id = init.default_vault.id.clone();

        let (mut ov, mut dt) =
            sample_login("AWS Console", "https://aws.amazon.com", "root", "InitPw#1");
        let item = mac
            .create_item_at(&vault_id, &mut ov, &mut dt, 1_000)
            .unwrap();

        let bootstrap = mac.export_account_bootstrap().unwrap();
        let initial_delta = mac.export_sync_delta().unwrap();
        mac.acknowledge_sync_pushed(&initial_delta).unwrap();

        // iPhone joins using CloudKit bootstrap + encrypted delta while LOCKED!
        let mut iphone = VaultSession::open_in_memory().unwrap();
        iphone.bootstrap_from_remote(&bootstrap).unwrap();
        iphone.apply_sync_delta(&initial_delta).unwrap();
        iphone.unlock("SyncMaster#1", &init.secret_key).unwrap();
        assert_eq!(iphone.list_items(None, None, None, false).unwrap().len(), 1);

        // Now both devices go offline and concurrently edit the SAME item!
        let (mut mac_ov, mut mac_dt) = sample_login(
            "AWS Console",
            "https://aws.amazon.com",
            "root",
            "MacOfflinePw#2000",
        );
        mac.update_item_at(&item.id, &mut mac_ov, &mut mac_dt, 2_000)
            .unwrap();

        let (mut ios_ov, mut ios_dt) = sample_login(
            "AWS Console",
            "https://aws.amazon.com",
            "root",
            "iPhoneOfflinePw#2050",
        );
        iphone
            .update_item_at(&item.id, &mut ios_ov, &mut ios_dt, 2_050)
            .unwrap();

        // Exchange deltas (even applying delta on Mac while Mac is LOCKED to simulate APNs background push!)
        let mac_delta = mac.export_sync_delta().unwrap();
        mac.acknowledge_sync_pushed(&mac_delta).unwrap();

        let ios_stats = iphone.apply_sync_delta(&mac_delta).unwrap();
        assert_eq!(ios_stats.conflicts_archived, 1);

        let ios_delta = iphone.export_sync_delta().unwrap();
        iphone.acknowledge_sync_pushed(&ios_delta).unwrap();

        mac.lock(); // Lock Mac before background sync arrives!
        let mac_stats = mac.apply_sync_delta(&ios_delta).unwrap();
        assert_eq!(mac_stats.conflicts_archived, 1);

        // Unlock Mac and verify BOTH devices converged to iPhone's newer timestamp (2050)
        // AND preserved Mac's offline password ("MacOfflinePw#2000") in encrypted item_history!
        mac.unlock("SyncMaster#1", &init.secret_key).unwrap();

        let mac_active = mac.get_item_details(&item.id).unwrap();
        let ios_active = iphone.get_item_details(&item.id).unwrap();
        assert_eq!(
            mac_active.details.password.as_deref(),
            Some("iPhoneOfflinePw#2050")
        );
        assert_eq!(
            ios_active.details.password.as_deref(),
            Some("iPhoneOfflinePw#2050")
        );

        let mac_history = mac.get_item_history(&item.id).unwrap();
        let ios_history = iphone.get_item_history(&item.id).unwrap();
        assert!(mac_history.iter().any(|h| h.reason == "sync_conflict"
            && h.details.password.as_deref() == Some("MacOfflinePw#2000")));
        assert!(ios_history.iter().any(|h| h.reason == "sync_conflict"
            && h.details.password.as_deref() == Some("MacOfflinePw#2000")));
    }

    #[test]
    fn test_1pux_archive_import() {
        let mut tmp_zip = NamedTempFile::new().unwrap();
        {
            let mut zip_writer = zip::ZipWriter::new(&mut tmp_zip);
            zip_writer
                .start_file("export.data", SimpleFileOptions::default())
                .unwrap();
            let sample_1pux_json = r#"{
                "accounts": [{
                    "vaults": [{
                        "attrs": { "name": "1P Migrated", "desc": "Imported from 1Password 8" },
                        "items": [{
                            "favIndex": 1,
                            "categoryUuid": "001",
                            "overview": {
                                "title": "Cloudflare",
                                "subtitle": "ops@company.com",
                                "url": "https://dash.cloudflare.com",
                                "tags": ["infra", "prod"]
                            },
                            "details": {
                                "loginFields": [
                                    { "value": "ops@company.com", "designation": "username", "fieldType": "T" },
                                    { "value": "Cf-Prod-Secret-2026!", "designation": "password", "fieldType": "P" }
                                ],
                                "notesPlain": "Imported cleanly from 1pux",
                                "sections": [{
                                    "title": "Security",
                                    "fields": [
                                        { "title": "one-time password", "id": "TOTP_1", "value": { "totp": "JBSWY3DPEHPK3PXP" } },
                                        { "title": "Account ID", "id": "acc_id", "value": { "string": "cf-998877" } }
                                    ]
                                }],
                                "passwordHistory": [
                                    { "value": "Cf-Old-2025!", "time": 1700000000 }
                                ]
                            }
                        }]
                    }]
                }]
            }"#;
            zip_writer.write_all(sample_1pux_json.as_bytes()).unwrap();
            zip_writer.finish().unwrap();
        }

        let mut session = VaultSession::open_in_memory().unwrap();
        session
            .initialize_account(
                "import@example.com",
                "Master#Import",
                KdfParams::fast_test(),
            )
            .unwrap();

        let (vaults_created, items_imported) = session.import_1pux(tmp_zip.path()).unwrap();
        assert_eq!(vaults_created, 1);
        assert_eq!(items_imported, 1);

        let items = session
            .list_items(None, None, Some("cloudflare"), false)
            .unwrap();
        assert_eq!(items.len(), 1);
        assert!(items[0].overview.has_totp);

        let details = session.get_item_details(&items[0].id).unwrap();
        assert_eq!(
            details.details.password.as_deref(),
            Some("Cf-Prod-Secret-2026!")
        );
        assert_eq!(details.details.custom_fields.len(), 1);
        assert_eq!(details.details.password_history.len(), 1);
    }
}
