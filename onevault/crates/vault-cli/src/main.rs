use chrono::Utc;
use clap::{Parser, Subcommand};
use std::path::PathBuf;
use std::process::ExitCode;

use vault_core::crypto::kdf::KdfParams;
use vault_core::generator::{
    generate_passphrase, generate_password, PassphrasePolicy, PasswordPolicy,
};
use vault_core::models::item::{ItemCategory, ItemDetails, ItemOverview};
use vault_core::totp::generate_totp_code;
use vault_core::VaultSession;

#[derive(Parser)]
#[command(
    name = "ov",
    version,
    about = "OneVault CLI (1Password-compatible zero-knowledge vault engine & verifier)"
)]
struct Cli {
    #[command(subcommand)]
    command: Commands,
}

#[derive(Subcommand)]
enum Commands {
    /// Initialize a new encrypted OneVault SQLite database and generate a 128-bit Secret Key
    Init {
        #[arg(long)]
        db: PathBuf,
        #[arg(long)]
        email: String,
        #[arg(long)]
        master_password: String,
    },
    /// Add an encrypted Login item to the default or specified vault
    AddLogin {
        #[arg(long)]
        db: PathBuf,
        #[arg(long)]
        master_password: String,
        #[arg(long)]
        secret_key: String,
        #[arg(long)]
        vault_id: Option<String>,
        #[arg(long)]
        title: String,
        #[arg(long)]
        username: String,
        #[arg(long)]
        item_password: String,
        #[arg(long)]
        url: Vec<String>,
        #[arg(long)]
        app_id: Vec<String>,
        #[arg(long)]
        totp: Option<String>,
    },
    /// List decrypted Item Overviews (without decrypting passwords in Item Details)
    List {
        #[arg(long)]
        db: PathBuf,
        #[arg(long)]
        master_password: String,
        #[arg(long)]
        secret_key: String,
        #[arg(long)]
        query: Option<String>,
    },
    /// Decrypt and display full Item Details (including live TOTP if configured)
    Get {
        #[arg(long)]
        db: PathBuf,
        #[arg(long)]
        master_password: String,
        #[arg(long)]
        secret_key: String,
        #[arg(long)]
        id: String,
    },
    /// Simulate macOS / iOS AutoFill matching & resolution for a URL or App Bundle ID
    Autofill {
        #[arg(long)]
        db: PathBuf,
        #[arg(long)]
        master_password: String,
        #[arg(long)]
        secret_key: String,
        #[arg(long)]
        url: Option<String>,
        #[arg(long)]
        app_id: Option<String>,
    },
    /// Run a local Watchtower security audit
    Watchtower {
        #[arg(long)]
        db: PathBuf,
        #[arg(long)]
        master_password: String,
        #[arg(long)]
        secret_key: String,
    },
    /// Import a 1Password 8 .1pux archive
    Import1pux {
        #[arg(long)]
        db: PathBuf,
        #[arg(long)]
        master_password: String,
        #[arg(long)]
        secret_key: String,
        #[arg(long)]
        archive: PathBuf,
    },
    /// Generate a high-entropy random character password
    GenPassword {
        #[arg(long, default_value_t = 24)]
        length: usize,
        #[arg(long, default_value_t = false)]
        no_symbols: bool,
    },
    /// Generate a memorable Diceware passphrase
    GenPassphrase {
        #[arg(long, default_value_t = 5)]
        words: usize,
        #[arg(long, default_value = "-")]
        separator: String,
    },
    /// Compute a live RFC 6238 TOTP code from an otpauth:// URI or Base32 secret
    Totp {
        #[arg(long)]
        secret: String,
    },
}

fn main() -> ExitCode {
    let cli = Cli::parse();
    match run(cli) {
        Ok(()) => ExitCode::SUCCESS,
        Err(err) => {
            eprintln!("Error: {err}");
            ExitCode::FAILURE
        }
    }
}

fn run(cli: Cli) -> Result<(), Box<dyn std::error::Error>> {
    match cli.command {
        Commands::Init {
            db,
            email,
            master_password,
        } => {
            let mut session = VaultSession::open(db)?;
            let bundle = session.initialize_account(
                &email,
                &master_password,
                KdfParams::apple_cross_platform(),
            )?;
            println!("{}", serde_json::to_string_pretty(&bundle)?);
        }
        Commands::AddLogin {
            db,
            master_password,
            secret_key,
            vault_id,
            title,
            username,
            item_password,
            url,
            app_id,
            totp,
        } => {
            let mut session = VaultSession::open(db)?;
            session.unlock(&master_password, &secret_key)?;
            let target_vault = match vault_id {
                Some(v) => v,
                None => session
                    .list_vaults()?
                    .first()
                    .ok_or("no vaults found")?
                    .id
                    .clone(),
            };
            let overview = ItemOverview {
                title,
                subtitle: username.clone(),
                category: ItemCategory::Login,
                urls: url,
                app_identifiers: app_id,
                tags: vec![],
                favorite: false,
                has_totp: totp.is_some(),
            };
            let details =
                ItemDetails::login(Some(username), Some(item_password), totp, String::new());
            let created = session.create_item(&target_vault, overview, details)?;
            println!("{}", serde_json::to_string_pretty(&created)?);
        }
        Commands::List {
            db,
            master_password,
            secret_key,
            query,
        } => {
            let mut session = VaultSession::open(db)?;
            session.unlock(&master_password, &secret_key)?;
            let items = session.list_items(None, None, query.as_deref(), false)?;
            println!("{}", serde_json::to_string_pretty(&items)?);
        }
        Commands::Get {
            db,
            master_password,
            secret_key,
            id,
        } => {
            let mut session = VaultSession::open(db)?;
            session.unlock(&master_password, &secret_key)?;
            let item = session.get_item_details(&id)?;
            let now = Utc::now().timestamp() as u64;
            let totp = session.get_item_totp(&id, now).ok();
            let out = serde_json::json!({
                "item": item,
                "live_totp": totp,
            });
            println!("{}", serde_json::to_string_pretty(&out)?);
        }
        Commands::Autofill {
            db,
            master_password,
            secret_key,
            url,
            app_id,
        } => {
            let mut session = VaultSession::open(db)?;
            session.unlock(&master_password, &secret_key)?;
            let candidates = session.autofill_candidates(url.as_deref(), app_id.as_deref())?;
            let now = Utc::now().timestamp() as u64;
            let resolved: Vec<_> = candidates
                .iter()
                .filter_map(|c| {
                    session
                        .resolve_autofill_credential(&c.item.id, now)
                        .ok()
                        .map(|cred| {
                            serde_json::json!({
                                "score": c.score,
                                "match_kind": c.match_kind,
                                "matched_target": c.matched_target,
                                "credential": cred,
                            })
                        })
                })
                .collect();
            println!("{}", serde_json::to_string_pretty(&resolved)?);
        }
        Commands::Watchtower {
            db,
            master_password,
            secret_key,
        } => {
            let mut session = VaultSession::open(db)?;
            session.unlock(&master_password, &secret_key)?;
            let report = session.run_watchtower(Utc::now().timestamp())?;
            println!("{}", serde_json::to_string_pretty(&report)?);
        }
        Commands::Import1pux {
            db,
            master_password,
            secret_key,
            archive,
        } => {
            let mut session = VaultSession::open(db)?;
            session.unlock(&master_password, &secret_key)?;
            let (vaults_created, items_imported) = session.import_1pux(archive)?;
            println!(
                "{}",
                serde_json::to_string_pretty(&serde_json::json!({
                    "vaults_created": vaults_created,
                    "items_imported": items_imported,
                }))?
            );
        }
        Commands::GenPassword { length, no_symbols } => {
            let secret = generate_password(&PasswordPolicy {
                length,
                symbols: !no_symbols,
                ..Default::default()
            })?;
            println!("{}", serde_json::to_string_pretty(&secret)?);
        }
        Commands::GenPassphrase { words, separator } => {
            let secret = generate_passphrase(&PassphrasePolicy {
                word_count: words,
                separator,
                ..Default::default()
            })?;
            println!("{}", serde_json::to_string_pretty(&secret)?);
        }
        Commands::Totp { secret } => {
            let now = Utc::now().timestamp() as u64;
            let code = generate_totp_code(&secret, now)?;
            println!("{}", serde_json::to_string_pretty(&code)?);
        }
    }
    Ok(())
}
