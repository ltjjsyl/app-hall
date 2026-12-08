use rusqlite::{params, Connection, OptionalExtension};
use std::path::Path;

use crate::crypto::kdf::KdfParams;
use crate::error::VaultResult;

#[derive(Debug, Clone)]
pub struct StoredAccountHeader {
    pub account_id: String,
    pub email: String,
    pub salt: Vec<u8>,
    pub kdf_params: KdfParams,
    pub public_key: [u8; 32],
    pub encrypted_private_key: Vec<u8>,
    pub created_at: i64,
}

#[derive(Debug, Clone)]
pub struct StoredVaultRow {
    pub id: String,
    pub wrapped_vault_key: Vec<u8>,
    pub metadata_ciphertext: Vec<u8>,
    pub revision: i64,
    pub created_at: i64,
    pub updated_at: i64,
    pub dirty: bool,
}

#[derive(Debug, Clone)]
pub struct StoredItemRow {
    pub id: String,
    pub vault_id: String,
    pub overview_ciphertext: Vec<u8>,
    pub details_ciphertext: Vec<u8>,
    pub revision: i64,
    pub created_at: i64,
    pub updated_at: i64,
    pub deleted_at: Option<i64>,
    pub dirty: bool,
}

#[derive(Debug, Clone)]
pub struct StoredHistoryRow {
    pub history_id: String,
    pub item_id: String,
    pub vault_id: String,
    pub revision: i64,
    pub reason: String,
    pub overview_ciphertext: Vec<u8>,
    pub details_ciphertext: Vec<u8>,
    pub archived_at: i64,
}

pub struct SqliteStore {
    conn: Connection,
}

impl SqliteStore {
    pub fn open(path: impl AsRef<Path>) -> VaultResult<Self> {
        let conn = Connection::open(path)?;
        let store = Self { conn };
        store.configure_and_migrate()?;
        Ok(store)
    }

    pub fn open_in_memory() -> VaultResult<Self> {
        let conn = Connection::open_in_memory()?;
        let store = Self { conn };
        store.configure_and_migrate()?;
        Ok(store)
    }

    fn configure_and_migrate(&self) -> VaultResult<()> {
        // WAL mode + busy_timeout is mandatory for safe concurrent reads/writes across
        // main SwiftUI app and ASCredentialProviderExtension in Apple App Groups.
        self.conn.execute_batch(
            "
            PRAGMA journal_mode = WAL;
            PRAGMA synchronous = NORMAL;
            PRAGMA foreign_keys = ON;
            PRAGMA busy_timeout = 5000;

            CREATE TABLE IF NOT EXISTS account_header (
                account_id TEXT PRIMARY KEY,
                email TEXT NOT NULL,
                salt BLOB NOT NULL,
                kdf_memory_kib INTEGER NOT NULL,
                kdf_iterations INTEGER NOT NULL,
                kdf_parallelism INTEGER NOT NULL,
                public_key BLOB NOT NULL,
                encrypted_private_key BLOB NOT NULL,
                created_at INTEGER NOT NULL
            );

            CREATE TABLE IF NOT EXISTS biometric_slots (
                slot_id TEXT PRIMARY KEY,
                account_id TEXT NOT NULL,
                encrypted_muk BLOB NOT NULL,
                created_at INTEGER NOT NULL
            );

            CREATE TABLE IF NOT EXISTS vaults (
                id TEXT PRIMARY KEY,
                wrapped_vault_key BLOB NOT NULL,
                metadata_ciphertext BLOB NOT NULL,
                revision INTEGER NOT NULL,
                created_at INTEGER NOT NULL,
                updated_at INTEGER NOT NULL,
                dirty INTEGER NOT NULL DEFAULT 1
            );

            CREATE TABLE IF NOT EXISTS items (
                id TEXT PRIMARY KEY,
                vault_id TEXT NOT NULL,
                overview_ciphertext BLOB NOT NULL,
                details_ciphertext BLOB NOT NULL,
                revision INTEGER NOT NULL,
                created_at INTEGER NOT NULL,
                updated_at INTEGER NOT NULL,
                deleted_at INTEGER,
                dirty INTEGER NOT NULL DEFAULT 1,
                FOREIGN KEY (vault_id) REFERENCES vaults(id) ON DELETE CASCADE
            );

            CREATE INDEX IF NOT EXISTS idx_items_vault_id ON items(vault_id);
            CREATE INDEX IF NOT EXISTS idx_items_dirty ON items(dirty);

            CREATE TABLE IF NOT EXISTS item_history (
                history_id TEXT PRIMARY KEY,
                item_id TEXT NOT NULL,
                vault_id TEXT NOT NULL,
                revision INTEGER NOT NULL,
                reason TEXT NOT NULL,
                overview_ciphertext BLOB NOT NULL,
                details_ciphertext BLOB NOT NULL,
                archived_at INTEGER NOT NULL
            );

            CREATE INDEX IF NOT EXISTS idx_item_history_item_id ON item_history(item_id);
            ",
        )?;
        Ok(())
    }

    pub fn get_account_header(&self) -> VaultResult<Option<StoredAccountHeader>> {
        let row = self
            .conn
            .query_row(
                "SELECT account_id, email, salt, kdf_memory_kib, kdf_iterations, kdf_parallelism,
                        public_key, encrypted_private_key, created_at
                 FROM account_header LIMIT 1",
                [],
                |r| {
                    let pub_vec: Vec<u8> = r.get(6)?;
                    let mut public_key = [0u8; 32];
                    if pub_vec.len() == 32 {
                        public_key.copy_from_slice(&pub_vec);
                    }
                    Ok(StoredAccountHeader {
                        account_id: r.get(0)?,
                        email: r.get(1)?,
                        salt: r.get(2)?,
                        kdf_params: KdfParams {
                            memory_kib: r.get::<_, u32>(3)?,
                            iterations: r.get::<_, u32>(4)?,
                            parallelism: r.get::<_, u32>(5)?,
                        },
                        public_key,
                        encrypted_private_key: r.get(7)?,
                        created_at: r.get(8)?,
                    })
                },
            )
            .optional()?;
        Ok(row)
    }

    pub fn insert_account_header(&self, header: &StoredAccountHeader) -> VaultResult<()> {
        self.conn.execute(
            "INSERT INTO account_header (
                account_id, email, salt, kdf_memory_kib, kdf_iterations, kdf_parallelism,
                public_key, encrypted_private_key, created_at
            ) VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9)",
            params![
                header.account_id,
                header.email,
                header.salt,
                header.kdf_params.memory_kib,
                header.kdf_params.iterations,
                header.kdf_params.parallelism,
                header.public_key.as_slice(),
                header.encrypted_private_key,
                header.created_at,
            ],
        )?;
        Ok(())
    }

    pub fn update_account_credentials(
        &self,
        account_id: &str,
        new_salt: &[u8],
        new_params: KdfParams,
        new_encrypted_private_key: &[u8],
    ) -> VaultResult<()> {
        self.conn.execute(
            "UPDATE account_header
             SET salt = ?1, kdf_memory_kib = ?2, kdf_iterations = ?3, kdf_parallelism = ?4,
                 encrypted_private_key = ?5
             WHERE account_id = ?6",
            params![
                new_salt,
                new_params.memory_kib,
                new_params.iterations,
                new_params.parallelism,
                new_encrypted_private_key,
                account_id,
            ],
        )?;
        // Clear biometric slots after password rotation so stale MUK wrappers cannot survive
        self.conn.execute(
            "DELETE FROM biometric_slots WHERE account_id = ?1",
            params![account_id],
        )?;
        Ok(())
    }

    pub fn upsert_biometric_slot(
        &self,
        slot_id: &str,
        account_id: &str,
        encrypted_muk: &[u8],
        now: i64,
    ) -> VaultResult<()> {
        self.conn.execute(
            "INSERT INTO biometric_slots (slot_id, account_id, encrypted_muk, created_at)
             VALUES (?1, ?2, ?3, ?4)
             ON CONFLICT(slot_id) DO UPDATE SET
                account_id = excluded.account_id,
                encrypted_muk = excluded.encrypted_muk,
                created_at = excluded.created_at",
            params![slot_id, account_id, encrypted_muk, now],
        )?;
        Ok(())
    }

    pub fn get_biometric_slot(&self, slot_id: &str) -> VaultResult<Option<(String, Vec<u8>)>> {
        let row = self
            .conn
            .query_row(
                "SELECT account_id, encrypted_muk FROM biometric_slots WHERE slot_id = ?1",
                params![slot_id],
                |r| Ok((r.get(0)?, r.get(1)?)),
            )
            .optional()?;
        Ok(row)
    }

    pub fn delete_biometric_slot(&self, slot_id: &str) -> VaultResult<()> {
        self.conn.execute(
            "DELETE FROM biometric_slots WHERE slot_id = ?1",
            params![slot_id],
        )?;
        Ok(())
    }

    pub fn upsert_vault(&self, row: &StoredVaultRow) -> VaultResult<()> {
        self.conn.execute(
            "INSERT INTO vaults (id, wrapped_vault_key, metadata_ciphertext, revision, created_at, updated_at, dirty)
             VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7)
             ON CONFLICT(id) DO UPDATE SET
                wrapped_vault_key = excluded.wrapped_vault_key,
                metadata_ciphertext = excluded.metadata_ciphertext,
                revision = excluded.revision,
                updated_at = excluded.updated_at,
                dirty = excluded.dirty",
            params![
                row.id,
                row.wrapped_vault_key,
                row.metadata_ciphertext,
                row.revision,
                row.created_at,
                row.updated_at,
                i32::from(row.dirty),
            ],
        )?;
        Ok(())
    }

    pub fn get_vault(&self, vault_id: &str) -> VaultResult<Option<StoredVaultRow>> {
        let row = self
            .conn
            .query_row(
                "SELECT id, wrapped_vault_key, metadata_ciphertext, revision, created_at, updated_at, dirty
                 FROM vaults WHERE id = ?1",
                params![vault_id],
                |r| {
                    Ok(StoredVaultRow {
                        id: r.get(0)?,
                        wrapped_vault_key: r.get(1)?,
                        metadata_ciphertext: r.get(2)?,
                        revision: r.get(3)?,
                        created_at: r.get(4)?,
                        updated_at: r.get(5)?,
                        dirty: r.get::<_, i32>(6)? != 0,
                    })
                },
            )
            .optional()?;
        Ok(row)
    }

    pub fn list_vault_rows(&self) -> VaultResult<Vec<StoredVaultRow>> {
        let mut stmt = self.conn.prepare(
            "SELECT id, wrapped_vault_key, metadata_ciphertext, revision, created_at, updated_at, dirty
             FROM vaults ORDER BY created_at ASC",
        )?;
        let rows = stmt
            .query_map([], |r| {
                Ok(StoredVaultRow {
                    id: r.get(0)?,
                    wrapped_vault_key: r.get(1)?,
                    metadata_ciphertext: r.get(2)?,
                    revision: r.get(3)?,
                    created_at: r.get(4)?,
                    updated_at: r.get(5)?,
                    dirty: r.get::<_, i32>(6)? != 0,
                })
            })?
            .collect::<Result<Vec<_>, _>>()?;
        Ok(rows)
    }

    pub fn upsert_item(&self, row: &StoredItemRow) -> VaultResult<()> {
        self.conn.execute(
            "INSERT INTO items (
                id, vault_id, overview_ciphertext, details_ciphertext, revision,
                created_at, updated_at, deleted_at, dirty
            ) VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9)
            ON CONFLICT(id) DO UPDATE SET
                vault_id = excluded.vault_id,
                overview_ciphertext = excluded.overview_ciphertext,
                details_ciphertext = excluded.details_ciphertext,
                revision = excluded.revision,
                updated_at = excluded.updated_at,
                deleted_at = excluded.deleted_at,
                dirty = excluded.dirty",
            params![
                row.id,
                row.vault_id,
                row.overview_ciphertext,
                row.details_ciphertext,
                row.revision,
                row.created_at,
                row.updated_at,
                row.deleted_at,
                i32::from(row.dirty),
            ],
        )?;
        Ok(())
    }

    pub fn get_item_row(&self, item_id: &str) -> VaultResult<Option<StoredItemRow>> {
        let row = self
            .conn
            .query_row(
                "SELECT id, vault_id, overview_ciphertext, details_ciphertext, revision,
                        created_at, updated_at, deleted_at, dirty
                 FROM items WHERE id = ?1",
                params![item_id],
                |r| {
                    Ok(StoredItemRow {
                        id: r.get(0)?,
                        vault_id: r.get(1)?,
                        overview_ciphertext: r.get(2)?,
                        details_ciphertext: r.get(3)?,
                        revision: r.get(4)?,
                        created_at: r.get(5)?,
                        updated_at: r.get(6)?,
                        deleted_at: r.get(7)?,
                        dirty: r.get::<_, i32>(8)? != 0,
                    })
                },
            )
            .optional()?;
        Ok(row)
    }

    pub fn list_item_rows(&self) -> VaultResult<Vec<StoredItemRow>> {
        let mut stmt = self.conn.prepare(
            "SELECT id, vault_id, overview_ciphertext, details_ciphertext, revision,
                    created_at, updated_at, deleted_at, dirty
             FROM items ORDER BY updated_at DESC",
        )?;
        let rows = stmt
            .query_map([], |r| {
                Ok(StoredItemRow {
                    id: r.get(0)?,
                    vault_id: r.get(1)?,
                    overview_ciphertext: r.get(2)?,
                    details_ciphertext: r.get(3)?,
                    revision: r.get(4)?,
                    created_at: r.get(5)?,
                    updated_at: r.get(6)?,
                    deleted_at: r.get(7)?,
                    dirty: r.get::<_, i32>(8)? != 0,
                })
            })?
            .collect::<Result<Vec<_>, _>>()?;
        Ok(rows)
    }

    pub fn insert_history_row(&self, row: &StoredHistoryRow) -> VaultResult<()> {
        self.conn.execute(
            "INSERT INTO item_history (
                history_id, item_id, vault_id, revision, reason,
                overview_ciphertext, details_ciphertext, archived_at
            ) VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8)",
            params![
                row.history_id,
                row.item_id,
                row.vault_id,
                row.revision,
                row.reason,
                row.overview_ciphertext,
                row.details_ciphertext,
                row.archived_at,
            ],
        )?;
        Ok(())
    }

    pub fn list_history_rows(&self, item_id: &str) -> VaultResult<Vec<StoredHistoryRow>> {
        let mut stmt = self.conn.prepare(
            "SELECT history_id, item_id, vault_id, revision, reason,
                    overview_ciphertext, details_ciphertext, archived_at
             FROM item_history
             WHERE item_id = ?1
             ORDER BY archived_at DESC, revision DESC",
        )?;
        let rows = stmt
            .query_map(params![item_id], |r| {
                Ok(StoredHistoryRow {
                    history_id: r.get(0)?,
                    item_id: r.get(1)?,
                    vault_id: r.get(2)?,
                    revision: r.get(3)?,
                    reason: r.get(4)?,
                    overview_ciphertext: r.get(5)?,
                    details_ciphertext: r.get(6)?,
                    archived_at: r.get(7)?,
                })
            })?
            .collect::<Result<Vec<_>, _>>()?;
        Ok(rows)
    }

    pub fn list_dirty_vaults(&self) -> VaultResult<Vec<StoredVaultRow>> {
        Ok(self
            .list_vault_rows()?
            .into_iter()
            .filter(|v| v.dirty)
            .collect())
    }

    pub fn list_dirty_items(&self) -> VaultResult<Vec<StoredItemRow>> {
        Ok(self
            .list_item_rows()?
            .into_iter()
            .filter(|i| i.dirty)
            .collect())
    }

    pub fn clear_dirty_flags(&self, vault_ids: &[String], item_ids: &[String]) -> VaultResult<()> {
        for vid in vault_ids {
            self.conn
                .execute("UPDATE vaults SET dirty = 0 WHERE id = ?1", params![vid])?;
        }
        for iid in item_ids {
            self.conn
                .execute("UPDATE items SET dirty = 0 WHERE id = ?1", params![iid])?;
        }
        Ok(())
    }
}
