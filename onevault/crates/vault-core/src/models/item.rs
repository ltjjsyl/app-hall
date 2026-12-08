use serde::{Deserialize, Serialize};
use zeroize::Zeroize;

/// Supported 1Password-equivalent item categories.
#[derive(Debug, Clone, Copy, Serialize, Deserialize, PartialEq, Eq, Hash)]
#[serde(rename_all = "snake_case")]
pub enum ItemCategory {
    Login,
    SecureNote,
    CreditCard,
    ApiCredential,
    SshKey,
    Identity,
}

impl ItemCategory {
    pub fn as_str(&self) -> &'static str {
        match self {
            ItemCategory::Login => "login",
            ItemCategory::SecureNote => "secure_note",
            ItemCategory::CreditCard => "credit_card",
            ItemCategory::ApiCredential => "api_credential",
            ItemCategory::SshKey => "ssh_key",
            ItemCategory::Identity => "identity",
        }
    }

    pub fn from_str_lossy(s: &str) -> Self {
        match s.to_ascii_lowercase().as_str() {
            "login" => ItemCategory::Login,
            "secure_note" | "securenote" | "note" => ItemCategory::SecureNote,
            "credit_card" | "creditcard" => ItemCategory::CreditCard,
            "api_credential" | "apicredential" | "api" => ItemCategory::ApiCredential,
            "ssh_key" | "sshkey" | "ssh" => ItemCategory::SshKey,
            "identity" => ItemCategory::Identity,
            _ => ItemCategory::SecureNote,
        }
    }
}

/// Lightweight, secret-free item metadata encrypted independently of `ItemDetails`.
/// Decrypted upon Vault unlock to power instant UI list search, filtering, and AutoFill matching
/// without loading plaintext passwords into memory.
#[derive(Debug, Clone, Serialize, Deserialize, PartialEq, Eq)]
pub struct ItemOverview {
    pub title: String,
    /// Non-secret display subtitle (e.g., username/email or masked card tail `•••• 4242`).
    pub subtitle: String,
    pub category: ItemCategory,
    /// Associated web URLs for Safari / browser AutoFill matching.
    pub urls: Vec<String>,
    /// Associated Apple Bundle IDs (e.g., `com.github.ios`) for native App AutoFill.
    pub app_identifiers: Vec<String>,
    pub tags: Vec<String>,
    pub favorite: bool,
    /// Indicates whether a TOTP 2FA secret is configured in `ItemDetails`.
    pub has_totp: bool,
}

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq, Eq, Zeroize)]
pub struct CreditCardDetails {
    pub cardholder_name: String,
    pub number: String,
    pub expiry_month: u8,
    pub expiry_year: u16,
    pub cvv: String,
    pub pin: Option<String>,
}

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq, Eq, Zeroize)]
pub struct ApiCredentialDetails {
    pub api_key: String,
    pub api_secret: String,
    pub endpoint: String,
    pub expires_at: Option<i64>,
}

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq, Eq, Zeroize)]
pub struct SshKeyDetails {
    pub private_key_pem: String,
    pub public_key: String,
    pub fingerprint: String,
    pub key_type: String,
}

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq, Eq, Zeroize)]
pub struct CustomField {
    pub id: String,
    pub section: String,
    pub label: String,
    pub value: String,
    pub concealed: bool,
}

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq, Eq, Zeroize)]
pub struct PasswordHistoryEntry {
    pub password: String,
    pub replaced_at: i64,
}

/// Sensitive item payload encrypted separately from `ItemOverview`.
/// Decrypted strictly on demand when viewing an item, copying a secret, or executing AutoFill.
#[derive(Debug, Clone, Default, Serialize, Deserialize, PartialEq, Eq)]
pub struct ItemDetails {
    pub username: Option<String>,
    pub password: Option<String>,
    pub totp_uri: Option<String>,
    pub notes: String,
    pub credit_card: Option<CreditCardDetails>,
    pub api_credential: Option<ApiCredentialDetails>,
    pub ssh_key: Option<SshKeyDetails>,
    pub custom_fields: Vec<CustomField>,
    pub password_history: Vec<PasswordHistoryEntry>,
    pub password_updated_at: Option<i64>,
}

impl ItemDetails {
    pub fn login(
        username: Option<String>,
        password: Option<String>,
        totp_uri: Option<String>,
        notes: String,
    ) -> Self {
        Self {
            username,
            password,
            totp_uri,
            notes,
            credit_card: None,
            api_credential: None,
            ssh_key: None,
            custom_fields: Vec::new(),
            password_history: Vec::new(),
            password_updated_at: None,
        }
    }

    pub fn secure_note(notes: String) -> Self {
        Self::login(None, None, None, notes)
    }
}

impl Drop for ItemDetails {
    fn drop(&mut self) {
        if let Some(ref mut u) = self.username {
            u.zeroize();
        }
        if let Some(ref mut p) = self.password {
            p.zeroize();
        }
        if let Some(ref mut t) = self.totp_uri {
            t.zeroize();
        }
        self.notes.zeroize();
        if let Some(ref mut cc) = self.credit_card {
            cc.zeroize();
        }
        if let Some(ref mut api) = self.api_credential {
            api.zeroize();
        }
        if let Some(ref mut ssh) = self.ssh_key {
            ssh.zeroize();
        }
        for f in &mut self.custom_fields {
            f.zeroize();
        }
        for h in &mut self.password_history {
            h.zeroize();
        }
    }
}

/// Summary row combining database metadata with decrypted `ItemOverview`.
#[derive(Debug, Clone, Serialize, Deserialize, PartialEq, Eq)]
pub struct ItemSummary {
    pub id: String,
    pub vault_id: String,
    pub overview: ItemOverview,
    pub revision: i64,
    pub created_at: i64,
    pub updated_at: i64,
    pub deleted_at: Option<i64>,
}

/// Full decrypted item returned only on explicit single-item inspection or AutoFill selection.
#[derive(Debug, Clone, Serialize, Deserialize, PartialEq, Eq)]
pub struct DecryptedItem {
    pub summary: ItemSummary,
    pub details: ItemDetails,
}

/// Historical snapshot of an item (created on updates or concurrent multi-device sync conflicts).
#[derive(Debug, Clone, Serialize, Deserialize, PartialEq, Eq)]
pub struct ItemHistoryRecord {
    pub history_id: String,
    pub item_id: String,
    pub vault_id: String,
    pub revision: i64,
    pub reason: String,
    pub archived_at: i64,
    pub overview: ItemOverview,
    pub details: ItemDetails,
}
