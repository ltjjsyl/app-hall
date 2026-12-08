use rand::rngs::OsRng;
use rand::seq::SliceRandom;
use rand::Rng;
use serde::{Deserialize, Serialize};

use crate::error::{VaultError, VaultResult};

const LOWERCASE: &[u8] = b"abcdefghijkmnopqrstuvwxyz";
const LOWERCASE_ALL: &[u8] = b"abcdefghijklmnopqrstuvwxyz";
const UPPERCASE: &[u8] = b"ABCDEFGHJKLMNPQRSTUVWXYZ";
const UPPERCASE_ALL: &[u8] = b"ABCDEFGHIJKLMNOPQRSTUVWXYZ";
const DIGITS: &[u8] = b"23456789";
const DIGITS_ALL: &[u8] = b"0123456789";
const SYMBOLS: &[u8] = b"!@#$%^&*()-_=+[]{}:,.?";

/// Curated 128-word Diceware-style dictionary (7 bits of pure entropy per word).
const WORDLIST: &[&str] = &[
    "amber", "anchor", "apple", "arctic", "arrow", "atlas", "autumn", "avalon", "badger", "bamboo",
    "beacon", "bison", "breeze", "bridge", "bronze", "canyon", "carbon", "cedar", "chalet",
    "cipher", "citrus", "cobalt", "comet", "coral", "cosmos", "crane", "crest", "crystal",
    "cypress", "dagger", "dawn", "delta", "desert", "dolphin", "dragon", "drift", "eagle", "echo",
    "eclipse", "ember", "emerald", "falcon", "fable", "fjord", "flame", "flint", "forest",
    "fossil", "frost", "galaxy", "garnet", "geyser", "glacier", "granite", "grove", "harbor",
    "harvest", "hazel", "helium", "heron", "horizon", "hunter", "indigo", "island", "ivory",
    "jasper", "jungle", "juniper", "karma", "kernel", "lagoon", "lantern", "laurel", "legend",
    "lemon", "linen", "lotus", "lunar", "magnet", "maple", "marble", "meadow", "meteor", "mirage",
    "monarch", "moss", "nebula", "nectar", "nickel", "nimbus", "noble", "nomad", "nordic", "oasis",
    "obsidian", "ocean", "olive", "onyx", "opal", "orbit", "orchid", "osprey", "otter", "oxygen",
    "panda", "panther", "pebble", "phoenix", "pioneer", "planet", "plasma", "plume", "polar",
    "prism", "pulsar", "quartz", "quiver", "raven", "reef", "ridge", "river", "rocket", "saffron",
    "shield", "silver", "solstice", "sparrow", "summit",
];

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct PasswordPolicy {
    pub length: usize,
    pub uppercase: bool,
    pub lowercase: bool,
    pub digits: bool,
    pub symbols: bool,
    pub avoid_ambiguous: bool,
}

impl Default for PasswordPolicy {
    fn default() -> Self {
        Self {
            length: 20,
            uppercase: true,
            lowercase: true,
            digits: true,
            symbols: true,
            avoid_ambiguous: true,
        }
    }
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct PassphrasePolicy {
    pub word_count: usize,
    pub separator: String,
    pub capitalize: bool,
    pub include_number: bool,
}

impl Default for PassphrasePolicy {
    fn default() -> Self {
        Self {
            word_count: 5,
            separator: "-".to_string(),
            capitalize: false,
            include_number: true,
        }
    }
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
pub enum PasswordStrength {
    VeryWeak,
    Weak,
    Fair,
    Strong,
    Excellent,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct GeneratedSecret {
    pub value: String,
    pub entropy_bits: f64,
    pub strength: PasswordStrength,
}

/// Generates a CSPRNG character password guaranteeing at least one character from every enabled character set.
pub fn generate_password(policy: &PasswordPolicy) -> VaultResult<GeneratedSecret> {
    if !(4..=128).contains(&policy.length) {
        return Err(VaultError::ValidationError(
            "password length must be between 4 and 128".to_string(),
        ));
    }

    let mut active_sets: Vec<&[u8]> = Vec::new();
    if policy.lowercase {
        active_sets.push(if policy.avoid_ambiguous {
            LOWERCASE
        } else {
            LOWERCASE_ALL
        });
    }
    if policy.uppercase {
        active_sets.push(if policy.avoid_ambiguous {
            UPPERCASE
        } else {
            UPPERCASE_ALL
        });
    }
    if policy.digits {
        active_sets.push(if policy.avoid_ambiguous {
            DIGITS
        } else {
            DIGITS_ALL
        });
    }
    if policy.symbols {
        active_sets.push(SYMBOLS);
    }

    if active_sets.is_empty() {
        return Err(VaultError::ValidationError(
            "at least one character class must be enabled".to_string(),
        ));
    }
    if policy.length < active_sets.len() {
        return Err(VaultError::ValidationError(
            "password length is shorter than the number of required character classes".to_string(),
        ));
    }

    let mut combined_pool: Vec<u8> = Vec::new();
    let mut chars: Vec<u8> = Vec::with_capacity(policy.length);
    let mut rng = OsRng;

    // Guarantee at least one character from each selected class
    for set in &active_sets {
        combined_pool.extend_from_slice(set);
        let idx = rng.gen_range(0..set.len());
        chars.push(set[idx]);
    }

    while chars.len() < policy.length {
        let idx = rng.gen_range(0..combined_pool.len());
        chars.push(combined_pool[idx]);
    }

    // Cryptographically shuffle so guaranteed characters don't sit at predictable indices
    chars.shuffle(&mut rng);

    let value = String::from_utf8(chars)
        .map_err(|e| VaultError::CryptoError(format!("invalid utf8 generated: {e}")))?;
    let entropy_bits = (policy.length as f64) * (combined_pool.len() as f64).log2();
    let strength = classify_entropy(entropy_bits);

    Ok(GeneratedSecret {
        value,
        entropy_bits,
        strength,
    })
}

/// Generates a 1Password-style memorable Diceware passphrase (e.g. `cobalt-glacier-orchid-summit-42`).
pub fn generate_passphrase(policy: &PassphrasePolicy) -> VaultResult<GeneratedSecret> {
    if !(3..=16).contains(&policy.word_count) {
        return Err(VaultError::ValidationError(
            "passphrase word count must be between 3 and 16".to_string(),
        ));
    }

    let mut rng = OsRng;
    let mut parts: Vec<String> = Vec::with_capacity(policy.word_count + 1);

    for _ in 0..policy.word_count {
        let idx = rng.gen_range(0..WORDLIST.len());
        let word = WORDLIST[idx];
        if policy.capitalize {
            let mut chars = word.chars();
            let cap = match chars.next() {
                Some(first) => first.to_ascii_uppercase().to_string() + chars.as_str(),
                None => String::new(),
            };
            parts.push(cap);
        } else {
            parts.push(word.to_string());
        }
    }

    let mut entropy_bits = (policy.word_count as f64) * (WORDLIST.len() as f64).log2();
    if policy.include_number {
        let num = rng.gen_range(10..100);
        parts.push(num.to_string());
        entropy_bits += 90.0_f64.log2();
    }

    let value = parts.join(&policy.separator);
    let strength = classify_entropy(entropy_bits);

    Ok(GeneratedSecret {
        value,
        entropy_bits,
        strength,
    })
}

/// Estimates password entropy in bits for Watchtower auditing and UI strength meters.
pub fn estimate_password_entropy(password: &str) -> (f64, PasswordStrength) {
    if password.is_empty() {
        return (0.0, PasswordStrength::VeryWeak);
    }

    let mut has_lower = false;
    let mut has_upper = false;
    let mut has_digit = false;
    let mut has_symbol = false;
    let mut has_unicode = false;

    for ch in password.chars() {
        if ch.is_ascii_lowercase() {
            has_lower = true;
        } else if ch.is_ascii_uppercase() {
            has_upper = true;
        } else if ch.is_ascii_digit() {
            has_digit = true;
        } else if ch.is_ascii_punctuation() || ch == ' ' {
            has_symbol = true;
        } else {
            has_unicode = true;
        }
    }

    let mut pool_size = 0usize;
    if has_lower {
        pool_size += 26;
    }
    if has_upper {
        pool_size += 26;
    }
    if has_digit {
        pool_size += 10;
    }
    if has_symbol {
        pool_size += 32;
    }
    if has_unicode {
        pool_size += 100;
    }

    let unique_chars: std::collections::HashSet<char> = password.chars().collect();
    let char_count = password.chars().count();
    // Penalize heavy character repetition (e.g., "aaaaaaaaaaaa")
    let effective_len =
        (char_count as f64) * (0.5 + 0.5 * (unique_chars.len() as f64 / char_count as f64));
    let entropy = effective_len * (pool_size.max(2) as f64).log2();

    (entropy, classify_entropy(entropy))
}

pub fn classify_entropy(bits: f64) -> PasswordStrength {
    if bits < 36.0 {
        PasswordStrength::VeryWeak
    } else if bits < 50.0 {
        PasswordStrength::Weak
    } else if bits < 65.0 {
        PasswordStrength::Fair
    } else if bits < 85.0 {
        PasswordStrength::Strong
    } else {
        PasswordStrength::Excellent
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn test_password_generator_respects_all_classes() {
        let policy = PasswordPolicy::default();
        let secret = generate_password(&policy).unwrap();
        assert_eq!(secret.value.len(), 20);
        assert!(secret.value.chars().any(|c| c.is_ascii_lowercase()));
        assert!(secret.value.chars().any(|c| c.is_ascii_uppercase()));
        assert!(secret.value.chars().any(|c| c.is_ascii_digit()));
        assert!(secret.value.chars().any(|c| SYMBOLS.contains(&(c as u8))));
        assert_eq!(secret.strength, PasswordStrength::Excellent);
    }

    #[test]
    fn test_passphrase_generator() {
        let policy = PassphrasePolicy {
            word_count: 4,
            separator: "-".to_string(),
            capitalize: true,
            include_number: true,
        };
        let phrase = generate_passphrase(&policy).unwrap();
        let segments: Vec<&str> = phrase.value.split('-').collect();
        assert_eq!(segments.len(), 5);
        assert!(phrase.entropy_bits > 30.0);
    }
}
