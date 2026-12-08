use serde::Deserialize;
use std::fs::File;
use std::io::Read;
use std::path::Path;
use zip::ZipArchive;

use crate::error::{VaultError, VaultResult};
use crate::models::item::{
    CustomField, ItemCategory, ItemDetails, ItemOverview, PasswordHistoryEntry,
};

/// Parsed item ready to be encrypted into a OneVault database.
#[derive(Debug, Clone)]
pub struct ImportedVaultBundle {
    pub vault_name: String,
    pub vault_description: String,
    pub items: Vec<(ItemOverview, ItemDetails)>,
}

#[derive(Debug, Deserialize)]
struct OnePuxRoot {
    #[serde(default)]
    accounts: Vec<OnePuxAccount>,
}

#[derive(Debug, Deserialize)]
struct OnePuxAccount {
    #[serde(default)]
    vaults: Vec<OnePuxVault>,
}

#[derive(Debug, Deserialize)]
struct OnePuxVault {
    attrs: OnePuxVaultAttrs,
    #[serde(default)]
    items: Vec<OnePuxItem>,
}

#[derive(Debug, Deserialize)]
struct OnePuxVaultAttrs {
    #[serde(default)]
    name: String,
    #[serde(default)]
    desc: String,
}

#[derive(Debug, Deserialize)]
struct OnePuxItem {
    #[serde(default, rename = "favIndex")]
    fav_index: u32,
    #[serde(default, rename = "categoryUuid")]
    category_uuid: String,
    overview: OnePuxOverview,
    details: OnePuxDetails,
}

#[derive(Debug, Deserialize)]
struct OnePuxOverview {
    #[serde(default)]
    title: String,
    #[serde(default)]
    subtitle: String,
    #[serde(default)]
    url: String,
    #[serde(default)]
    urls: Vec<OnePuxUrlEntry>,
    #[serde(default)]
    tags: Vec<String>,
}

#[derive(Debug, Deserialize)]
struct OnePuxUrlEntry {
    #[serde(default)]
    url: String,
}

#[derive(Debug, Deserialize)]
struct OnePuxDetails {
    #[serde(default, rename = "loginFields")]
    login_fields: Vec<OnePuxLoginField>,
    #[serde(default, rename = "notesPlain")]
    notes_plain: Option<String>,
    #[serde(default)]
    sections: Vec<OnePuxSection>,
    #[serde(default, rename = "passwordHistory")]
    password_history: Vec<OnePuxPasswordHistory>,
}

#[derive(Debug, Deserialize)]
struct OnePuxLoginField {
    #[serde(default)]
    value: String,
    #[serde(default)]
    designation: String,
    #[serde(default, rename = "fieldType")]
    field_type: String,
}

#[derive(Debug, Deserialize)]
struct OnePuxSection {
    #[serde(default)]
    title: String,
    #[serde(default)]
    fields: Vec<OnePuxSectionField>,
}

#[derive(Debug, Deserialize)]
struct OnePuxSectionField {
    #[serde(default)]
    title: String,
    #[serde(default)]
    id: String,
    #[serde(default)]
    value: serde_json::Value,
}

#[derive(Debug, Deserialize)]
struct OnePuxPasswordHistory {
    #[serde(default)]
    value: String,
    #[serde(default)]
    time: i64,
}

/// Parses a 1Password 8 `.1pux` ZIP archive from disk.
pub fn parse_1pux_archive(path: impl AsRef<Path>) -> VaultResult<Vec<ImportedVaultBundle>> {
    let file = File::open(path.as_ref())
        .map_err(|e| VaultError::ImportError(format!("cannot open .1pux archive: {e}")))?;
    let mut zip = ZipArchive::new(file)
        .map_err(|e| VaultError::ImportError(format!("invalid .1pux zip format: {e}")))?;

    let mut export_file = zip.by_name("export.data").map_err(|_| {
        VaultError::ImportError("missing export.data inside .1pux archive".to_string())
    })?;

    let mut json_bytes = Vec::new();
    export_file
        .read_to_end(&mut json_bytes)
        .map_err(|e| VaultError::ImportError(format!("failed reading export.data: {e}")))?;

    parse_1pux_export_data_json(&json_bytes)
}

/// Parses raw `export.data` JSON extracted from a 1Password `.1pux` archive.
pub fn parse_1pux_export_data_json(json_bytes: &[u8]) -> VaultResult<Vec<ImportedVaultBundle>> {
    let root: OnePuxRoot = serde_json::from_slice(json_bytes)
        .map_err(|e| VaultError::ImportError(format!("invalid 1pux export.data JSON: {e}")))?;

    let mut bundles = Vec::new();

    for account in root.accounts {
        for vault in account.vaults {
            let vault_name = if vault.attrs.name.trim().is_empty() {
                "Imported Vault".to_string()
            } else {
                vault.attrs.name
            };

            let mut parsed_items = Vec::with_capacity(vault.items.len());
            for item in vault.items {
                let category = map_1pux_category(&item.category_uuid);

                let mut urls = Vec::new();
                if !item.overview.url.trim().is_empty() {
                    urls.push(item.overview.url.trim().to_string());
                }
                for u in item.overview.urls {
                    let trimmed = u.url.trim();
                    if !trimmed.is_empty() && !urls.iter().any(|existing| existing == trimmed) {
                        urls.push(trimmed.to_string());
                    }
                }

                let mut username: Option<String> = None;
                let mut password: Option<String> = None;
                for lf in item.details.login_fields {
                    if lf.designation == "username" && !lf.value.is_empty() {
                        username = Some(lf.value);
                    } else if (lf.designation == "password" || lf.field_type == "P")
                        && !lf.value.is_empty()
                    {
                        password = Some(lf.value);
                    }
                }

                let mut totp_uri: Option<String> = None;
                let mut custom_fields: Vec<CustomField> = Vec::new();

                for section in item.details.sections {
                    for field in section.fields {
                        if let Some(obj) = field.value.as_object() {
                            if let Some(totp_val) = obj.get("totp").and_then(|v| v.as_str()) {
                                if !totp_val.trim().is_empty() {
                                    totp_uri = Some(totp_val.trim().to_string());
                                    continue;
                                }
                            }
                            if let Some(concealed) = obj.get("concealed").and_then(|v| v.as_str()) {
                                if password.is_none()
                                    && field.title.to_ascii_lowercase().contains("password")
                                {
                                    password = Some(concealed.to_string());
                                } else {
                                    custom_fields.push(CustomField {
                                        id: if field.id.is_empty() {
                                            uuid::Uuid::new_v4().to_string()
                                        } else {
                                            field.id
                                        },
                                        section: section.title.clone(),
                                        label: field.title,
                                        value: concealed.to_string(),
                                        concealed: true,
                                    });
                                }
                                continue;
                            }
                            if let Some(s) = obj.get("string").and_then(|v| v.as_str()) {
                                custom_fields.push(CustomField {
                                    id: if field.id.is_empty() {
                                        uuid::Uuid::new_v4().to_string()
                                    } else {
                                        field.id
                                    },
                                    section: section.title.clone(),
                                    label: field.title,
                                    value: s.to_string(),
                                    concealed: false,
                                });
                            }
                        }
                    }
                }

                let subtitle = if !item.overview.subtitle.is_empty() {
                    item.overview.subtitle
                } else {
                    username.clone().unwrap_or_default()
                };

                let overview = ItemOverview {
                    title: if item.overview.title.is_empty() {
                        "Untitled".to_string()
                    } else {
                        item.overview.title
                    },
                    subtitle,
                    category,
                    urls,
                    app_identifiers: Vec::new(),
                    tags: item.overview.tags,
                    favorite: item.fav_index > 0,
                    has_totp: totp_uri.is_some(),
                };

                let password_history = item
                    .details
                    .password_history
                    .into_iter()
                    .filter(|h| !h.value.is_empty())
                    .map(|h| PasswordHistoryEntry {
                        password: h.value,
                        replaced_at: h.time,
                    })
                    .collect();

                let details = ItemDetails {
                    username,
                    password,
                    totp_uri,
                    notes: item.details.notes_plain.unwrap_or_default(),
                    credit_card: None,
                    api_credential: None,
                    ssh_key: None,
                    custom_fields,
                    password_history,
                    password_updated_at: None,
                };

                parsed_items.push((overview, details));
            }

            bundles.push(ImportedVaultBundle {
                vault_name,
                vault_description: vault.attrs.desc,
                items: parsed_items,
            });
        }
    }

    Ok(bundles)
}

fn map_1pux_category(category_uuid: &str) -> ItemCategory {
    match category_uuid {
        "001" => ItemCategory::Login,
        "002" => ItemCategory::CreditCard,
        "003" => ItemCategory::SecureNote,
        "004" => ItemCategory::Identity,
        "112" => ItemCategory::ApiCredential,
        "114" => ItemCategory::SshKey,
        _ => ItemCategory::Login,
    }
}
