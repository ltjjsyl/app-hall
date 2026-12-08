#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"

echo "============================================================"
echo " OneVault Comprehensive Verification Suite"
echo "============================================================"

echo ""
echo "[1/6] Checking Rust formatting (cargo fmt --check)..."
cargo fmt --manifest-path "${ROOT_DIR}/Cargo.toml" --all -- --check

echo ""
echo "[2/6] Running strict Clippy lints (-D warnings)..."
cargo clippy --manifest-path "${ROOT_DIR}/Cargo.toml" --workspace --all-targets -- -D warnings

echo ""
echo "[3/6] Running Rust workspace unit & integration tests..."
cargo test --manifest-path "${ROOT_DIR}/Cargo.toml" --workspace -- --nocapture

echo ""
echo "[4/6] Regenerating and validating UniFFI Swift bindings..."
"${SCRIPT_DIR}/generate-swift-bindings.sh"

SWIFT_GEN="${ROOT_DIR}/apple/Generated/vault_ffi.swift"
for symbol in \
    "open class OneVaultClient" \
    "public static func \`open\`(dbPath: String)" \
    "public static func openInMemory()" \
    "func initializeAccount(email: String, masterPassword: String)" \
    "func unlockWithBiometric(slotId: String, biometricKey: Data)" \
    "func autofillCandidates(targetUrl: String?, targetAppId: String?)" \
    "func resolveAutofillCredential(itemId: String, unixTimestampSecs: UInt64)" \
    "func applySyncDeltaJson(deltaJson: String)" \
    "public func ffiGeneratePassword(" \
    "public func ffiGeneratePassphrase(" \
    "public func ffiHibpPrefix("; do
    if ! grep -qF "${symbol}" "${SWIFT_GEN}"; then
        echo "FAIL: expected Swift UniFFI symbol missing: ${symbol}" >&2
        exit 1
    fi
done
echo "  -> Verified all critical UniFFI Swift symbols in apple/Generated/vault_ffi.swift"

echo ""
echo "[5/6] Running end-to-end CLI ('ov') verification on real SQLite WAL database..."
TMP_DIR="$(mktemp -d)"
trap 'rm -rf "${TMP_DIR}"' EXIT
DB_FILE="${TMP_DIR}/verify.sqlite"
OV_BIN="${ROOT_DIR}/target/debug/ov"

cargo build --manifest-path "${ROOT_DIR}/Cargo.toml" -p vault-cli --bin ov

INIT_JSON="$("${OV_BIN}" init \
    --db "${DB_FILE}" \
    --email "verify@onevault.dev" \
    --master-password "VerifyMaster#2026!")"

SECRET_KEY="$(echo "${INIT_JSON}" | jq -r '.secret_key')"
if [[ ! "${SECRET_KEY}" =~ ^A3-[A-Z2-7]{8}-[A-Z2-7]{8}-[A-Z2-7]{8}-[A-Z2-7]{8}$ ]]; then
    echo "FAIL: generated Secret Key does not match A3 Base32 format: ${SECRET_KEY}" >&2
    exit 1
fi
echo "  -> Initialized vault with 128-bit Secret Key: ${SECRET_KEY:0:12}..."

ADD_JSON="$("${OV_BIN}" add-login \
    --db "${DB_FILE}" \
    --master-password "VerifyMaster#2026!" \
    --secret-key "${SECRET_KEY}" \
    --title "GitHub Production" \
    --username "alice@onevault.dev" \
    --item-password "SuperUniqueSecret!987654" \
    --url "https://github.com/login" \
    --app-id "com.github.ios" \
    --totp "otpauth://totp/GitHub:alice?secret=JBSWY3DPEHPK3PXP&issuer=GitHub")"

ITEM_ID="$(echo "${ADD_JSON}" | jq -r '.id')"
echo "  -> Created encrypted login item: ${ITEM_ID}"

LIST_COUNT="$("${OV_BIN}" list \
    --db "${DB_FILE}" \
    --master-password "VerifyMaster#2026!" \
    --secret-key "${SECRET_KEY}" \
    --query "github" | jq 'length')"
[[ "${LIST_COUNT}" == "1" ]] || { echo "FAIL: expected 1 search hit, got ${LIST_COUNT}" >&2; exit 1; }

GET_JSON="$("${OV_BIN}" get \
    --db "${DB_FILE}" \
    --master-password "VerifyMaster#2026!" \
    --secret-key "${SECRET_KEY}" \
    --id "${ITEM_ID}")"
[[ "$(echo "${GET_JSON}" | jq -r '.item.details.password')" == "SuperUniqueSecret!987654" ]]
[[ "$(echo "${GET_JSON}" | jq -r '.live_totp.code | length')" == "6" ]]
echo "  -> On-demand decryption & live RFC 6238 TOTP verified"

# Positive subdomain AutoFill match
AUTOFILL_HIT="$("${OV_BIN}" autofill \
    --db "${DB_FILE}" \
    --master-password "VerifyMaster#2026!" \
    --secret-key "${SECRET_KEY}" \
    --url "https://gist.github.com" | jq 'length')"
[[ "${AUTOFILL_HIT}" == "1" ]] || { echo "FAIL: subdomain autofill failed" >&2; exit 1; }

# Negative phishing & HTTP downgrade checks
PHISH_HIT="$("${OV_BIN}" autofill \
    --db "${DB_FILE}" \
    --master-password "VerifyMaster#2026!" \
    --secret-key "${SECRET_KEY}" \
    --url "https://github.com.evil-attacker.org" | jq 'length')"
[[ "${PHISH_HIT}" == "0" ]] || { echo "FAIL: phishing domain matched!" >&2; exit 1; }

DOWNGRADE_HIT="$("${OV_BIN}" autofill \
    --db "${DB_FILE}" \
    --master-password "VerifyMaster#2026!" \
    --secret-key "${SECRET_KEY}" \
    --url "http://github.com/login" | jq 'length')"
[[ "${DOWNGRADE_HIT}" == "0" ]] || { echo "FAIL: HTTP downgrade matched!" >&2; exit 1; }
echo "  -> Anti-phishing & HTTP downgrade AutoFill guards verified"

WT_SCORE="$("${OV_BIN}" watchtower \
    --db "${DB_FILE}" \
    --master-password "VerifyMaster#2026!" \
    --secret-key "${SECRET_KEY}" | jq -r '.overall_score')"
[[ "${WT_SCORE}" == "100" ]] || { echo "FAIL: expected Watchtower score 100, got ${WT_SCORE}" >&2; exit 1; }
echo "  -> Watchtower security audit score verified: ${WT_SCORE}/100"

GEN_LEN="$("${OV_BIN}" gen-password --length 28 | jq -r '.value | length')"
[[ "${GEN_LEN}" == "28" ]]
PHRASE_WORDS="$("${OV_BIN}" gen-passphrase --words 5 | jq -r '.value | split("-") | length')"
[[ "${PHRASE_WORDS}" == "6" ]] # 5 words + trailing random 2-digit number
echo "  -> Password & Diceware passphrase generators verified"

echo ""
echo "[6/6] Forensic at-rest inspection (zero plaintext on SQLite disk files)..."
for forbidden in "GitHub Production" "alice@onevault.dev" "SuperUniqueSecret!987654" "JBSWY3DPEHPK3PXP"; do
    if grep -aFq "${forbidden}" "${DB_FILE}" "${DB_FILE}-wal" "${DB_FILE}-shm" 2>/dev/null; then
        echo "FAIL: plaintext string '${forbidden}' leaked to SQLite files!" >&2
        exit 1
    fi
done
echo "  -> Verified zero plaintext leakage across SQLite main DB and WAL/SHM files"

echo ""
echo "============================================================"
echo " ALL VERIFICATION CHECKS PASSED"
echo "============================================================"
