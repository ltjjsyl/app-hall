use base64::{engine::general_purpose::STANDARD as B64, Engine};
use chrono::Utc;
use serde::{Deserialize, Serialize};
use uuid::Uuid;

use crate::crypto::kdf::KdfParams;
use crate::error::{VaultError, VaultResult};
use crate::storage::sqlite::{
    SqliteStore, StoredAccountHeader, StoredHistoryRow, StoredItemRow, StoredVaultRow,
};

/// Zero-knowledge account header synced to CloudKit Private DB so secondary devices
/// (e.g. an iPhone joining an existing Mac vault) can bootstrap and unlock with Master Password + Secret Key.
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct AccountBootstrapRecord {
    pub account_id: String,
    pub email: String,
    pub salt_b64: String,
    pub kdf_params: KdfParams,
    pub public_key_b64: String,
    pub encrypted_private_key_b64: String,
    pub created_at: i64,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct EncryptedVaultRecord {
    pub id: String,
    pub wrapped_vault_key_b64: String,
    pub metadata_ciphertext_b64: String,
    pub revision: i64,
    pub created_at: i64,
    pub updated_at: i64,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct EncryptedItemRecord {
    pub id: String,
    pub vault_id: String,
    pub overview_ciphertext_b64: String,
    pub details_ciphertext_b64: String,
    pub revision: i64,
    pub created_at: i64,
    pub updated_at: i64,
    pub deleted_at: Option<i64>,
}

/// Transport-agnostic encrypted delta payload (compatible with CloudKit `CKRecord`, S3/WebDAV, or REST).
/// Contains strictly AEAD ciphertexts and wrapped keys — zero plaintext metadata or secrets.
#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct SyncDeltaBundle {
    pub vaults: Vec<EncryptedVaultRecord>,
    pub items: Vec<EncryptedItemRecord>,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize, PartialEq, Eq)]
pub struct SyncMergeStats {
    pub vaults_upserted: usize,
    pub items_upserted: usize,
    pub conflicts_archived: usize,
}

pub fn export_account_bootstrap(store: &SqliteStore) -> VaultResult<AccountBootstrapRecord> {
    let header = store
        .get_account_header()?
        .ok_or(VaultError::NotInitialized)?;

    Ok(AccountBootstrapRecord {
        account_id: header.account_id,
        email: header.email,
        salt_b64: B64.encode(&header.salt),
        kdf_params: header.kdf_params,
        public_key_b64: B64.encode(header.public_key),
        encrypted_private_key_b64: B64.encode(&header.encrypted_private_key),
        created_at: header.created_at,
    })
}

pub fn import_account_bootstrap(
    store: &SqliteStore,
    record: &AccountBootstrapRecord,
) -> VaultResult<()> {
    if store.get_account_header()?.is_some() {
        return Err(VaultError::AlreadyInitialized);
    }

    let salt = B64
        .decode(&record.salt_b64)
        .map_err(|e| VaultError::SerializationError(format!("invalid salt base64: {e}")))?;
    let pub_vec = B64
        .decode(&record.public_key_b64)
        .map_err(|e| VaultError::SerializationError(format!("invalid pubkey base64: {e}")))?;
    if pub_vec.len() != 32 {
        return Err(VaultError::ValidationError(
            "bootstrap public key must be 32 bytes".to_string(),
        ));
    }
    let mut public_key = [0u8; 32];
    public_key.copy_from_slice(&pub_vec);

    let encrypted_private_key = B64
        .decode(&record.encrypted_private_key_b64)
        .map_err(|e| VaultError::SerializationError(format!("invalid privkey base64: {e}")))?;

    store.insert_account_header(&StoredAccountHeader {
        account_id: record.account_id.clone(),
        email: record.email.clone(),
        salt,
        kdf_params: record.kdf_params,
        public_key,
        encrypted_private_key,
        created_at: record.created_at,
    })
}

/// Exports all locally modified (`dirty = 1`) encrypted vaults and items for upload to CloudKit / sync backend.
pub fn export_dirty_delta(store: &SqliteStore) -> VaultResult<SyncDeltaBundle> {
    let vaults = store
        .list_dirty_vaults()?
        .into_iter()
        .map(|v| EncryptedVaultRecord {
            id: v.id,
            wrapped_vault_key_b64: B64.encode(v.wrapped_vault_key),
            metadata_ciphertext_b64: B64.encode(v.metadata_ciphertext),
            revision: v.revision,
            created_at: v.created_at,
            updated_at: v.updated_at,
        })
        .collect();

    let items = store
        .list_dirty_items()?
        .into_iter()
        .map(|i| EncryptedItemRecord {
            id: i.id,
            vault_id: i.vault_id,
            overview_ciphertext_b64: B64.encode(i.overview_ciphertext),
            details_ciphertext_b64: B64.encode(i.details_ciphertext),
            revision: i.revision,
            created_at: i.created_at,
            updated_at: i.updated_at,
            deleted_at: i.deleted_at,
        })
        .collect();

    Ok(SyncDeltaBundle { vaults, items })
}

/// Exports a full snapshot of all encrypted vaults and items (useful for initial device sync or backup).
pub fn export_full_snapshot(store: &SqliteStore) -> VaultResult<SyncDeltaBundle> {
    let vaults = store
        .list_vault_rows()?
        .into_iter()
        .map(|v| EncryptedVaultRecord {
            id: v.id,
            wrapped_vault_key_b64: B64.encode(v.wrapped_vault_key),
            metadata_ciphertext_b64: B64.encode(v.metadata_ciphertext),
            revision: v.revision,
            created_at: v.created_at,
            updated_at: v.updated_at,
        })
        .collect();

    let items = store
        .list_item_rows()?
        .into_iter()
        .map(|i| EncryptedItemRecord {
            id: i.id,
            vault_id: i.vault_id,
            overview_ciphertext_b64: B64.encode(i.overview_ciphertext),
            details_ciphertext_b64: B64.encode(i.details_ciphertext),
            revision: i.revision,
            created_at: i.created_at,
            updated_at: i.updated_at,
            deleted_at: i.deleted_at,
        })
        .collect();

    Ok(SyncDeltaBundle { vaults, items })
}

/// Merges a remote encrypted delta into local SQLite storage.
///
/// Key architectural property: operates purely on authenticated ciphertexts without requiring
/// `MUK` or `VaultKey`s in memory, so iOS/macOS background silent push (`CKSyncEngine`) can
/// safely merge remote updates and archive conflicts even while the vault is LOCKED.
pub fn apply_remote_delta(
    store: &SqliteStore,
    bundle: &SyncDeltaBundle,
) -> VaultResult<SyncMergeStats> {
    let mut stats = SyncMergeStats::default();
    let now = Utc::now().timestamp();

    for rv in &bundle.vaults {
        let wrapped_vault_key = B64
            .decode(&rv.wrapped_vault_key_b64)
            .map_err(|e| VaultError::SerializationError(e.to_string()))?;
        let metadata_ciphertext = B64
            .decode(&rv.metadata_ciphertext_b64)
            .map_err(|e| VaultError::SerializationError(e.to_string()))?;

        let should_apply = match store.get_vault(&rv.id)? {
            None => true,
            Some(local) => {
                (rv.revision, rv.updated_at, metadata_ciphertext.as_slice())
                    > (
                        local.revision,
                        local.updated_at,
                        local.metadata_ciphertext.as_slice(),
                    )
            }
        };

        if should_apply {
            store.upsert_vault(&StoredVaultRow {
                id: rv.id.clone(),
                wrapped_vault_key,
                metadata_ciphertext,
                revision: rv.revision,
                created_at: rv.created_at,
                updated_at: rv.updated_at,
                dirty: false,
            })?;
            stats.vaults_upserted += 1;
        }
    }

    for ri in &bundle.items {
        let remote_ov = B64
            .decode(&ri.overview_ciphertext_b64)
            .map_err(|e| VaultError::SerializationError(e.to_string()))?;
        let remote_dt = B64
            .decode(&ri.details_ciphertext_b64)
            .map_err(|e| VaultError::SerializationError(e.to_string()))?;

        match store.get_item_row(&ri.id)? {
            None => {
                store.upsert_item(&StoredItemRow {
                    id: ri.id.clone(),
                    vault_id: ri.vault_id.clone(),
                    overview_ciphertext: remote_ov,
                    details_ciphertext: remote_dt,
                    revision: ri.revision,
                    created_at: ri.created_at,
                    updated_at: ri.updated_at,
                    deleted_at: ri.deleted_at,
                    dirty: false,
                })?;
                stats.items_upserted += 1;
            }
            Some(local) => {
                // Identical ciphertext already stored -> nothing to do
                if local.revision == ri.revision
                    && local.overview_ciphertext == remote_ov
                    && local.details_ciphertext == remote_dt
                {
                    continue;
                }

                let remote_tuple = (ri.revision, ri.updated_at, remote_ov.as_slice());
                let local_tuple = (
                    local.revision,
                    local.updated_at,
                    local.overview_ciphertext.as_slice(),
                );

                let is_conflict = local.dirty || local.revision == ri.revision;

                if remote_tuple > local_tuple {
                    // Remote wins; if local had concurrent unpushed edits or divergent same-revision state, archive local!
                    if is_conflict {
                        store.insert_history_row(&StoredHistoryRow {
                            history_id: Uuid::new_v4().to_string(),
                            item_id: local.id.clone(),
                            vault_id: local.vault_id.clone(),
                            revision: local.revision,
                            reason: "sync_conflict".to_string(),
                            overview_ciphertext: local.overview_ciphertext,
                            details_ciphertext: local.details_ciphertext,
                            archived_at: now,
                        })?;
                        stats.conflicts_archived += 1;
                    }

                    store.upsert_item(&StoredItemRow {
                        id: ri.id.clone(),
                        vault_id: ri.vault_id.clone(),
                        overview_ciphertext: remote_ov,
                        details_ciphertext: remote_dt,
                        revision: ri.revision,
                        created_at: ri.created_at,
                        updated_at: ri.updated_at,
                        deleted_at: ri.deleted_at,
                        dirty: false,
                    })?;
                    stats.items_upserted += 1;
                } else if is_conflict {
                    // Local wins over divergent remote edit -> archive remote version into item_history so zero secrets are lost!
                    store.insert_history_row(&StoredHistoryRow {
                        history_id: Uuid::new_v4().to_string(),
                        item_id: ri.id.clone(),
                        vault_id: ri.vault_id.clone(),
                        revision: ri.revision,
                        reason: "sync_conflict".to_string(),
                        overview_ciphertext: remote_ov,
                        details_ciphertext: remote_dt,
                        archived_at: now,
                    })?;
                    stats.conflicts_archived += 1;
                }
            }
        }
    }

    Ok(stats)
}
