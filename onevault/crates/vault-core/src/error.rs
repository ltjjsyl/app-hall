use thiserror::Error;

#[derive(Debug, Error)]
pub enum VaultError {
    #[error("Invalid Secret Key format or checksum mismatch: {0}")]
    InvalidSecretKey(String),

    #[error("Authentication failed: invalid master password, secret key, or corrupted ciphertext")]
    AuthenticationFailed,

    #[error("Vault session is currently locked")]
    VaultLocked,

    #[error("Vault database is already initialized")]
    AlreadyInitialized,

    #[error("Vault database is not initialized")]
    NotInitialized,

    #[error("Requested entity not found: {0}")]
    NotFound(String),

    #[error("Validation error: {0}")]
    ValidationError(String),

    #[error("Cryptographic operation failed: {0}")]
    CryptoError(String),

    #[error("Invalid TOTP secret or URI: {0}")]
    InvalidTotp(String),

    #[error("Import failed: {0}")]
    ImportError(String),

    #[error("Storage error: {0}")]
    StorageError(String),

    #[error("Serialization error: {0}")]
    SerializationError(String),
}

impl From<rusqlite::Error> for VaultError {
    fn from(err: rusqlite::Error) -> Self {
        VaultError::StorageError(err.to_string())
    }
}

impl From<serde_json::Error> for VaultError {
    fn from(err: serde_json::Error) -> Self {
        VaultError::SerializationError(err.to_string())
    }
}

pub type VaultResult<T> = Result<T, VaultError>;
