use serde::{Deserialize, Serialize};

/// Encrypted payload describing a Vault (name, description, SF Symbol icon).
#[derive(Debug, Clone, Serialize, Deserialize, PartialEq, Eq)]
pub struct VaultMetadata {
    pub name: String,
    pub description: String,
    pub icon: String,
}

/// Decrypted summary of a Vault presented to the UI.
#[derive(Debug, Clone, Serialize, Deserialize, PartialEq, Eq)]
pub struct VaultSummary {
    pub id: String,
    pub name: String,
    pub description: String,
    pub icon: String,
    pub revision: i64,
    pub created_at: i64,
    pub updated_at: i64,
}
