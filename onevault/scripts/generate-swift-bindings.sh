#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"
OUT_DIR="${ROOT_DIR}/apple/Generated"

echo "==> Building vault-ffi shared library and uniffi-bindgen..."
cargo build --manifest-path "${ROOT_DIR}/Cargo.toml" -p vault-ffi

if [[ "$(uname -s)" == "Darwin" ]]; then
    LIB_PATH="${ROOT_DIR}/target/debug/libvault_ffi.dylib"
else
    LIB_PATH="${ROOT_DIR}/target/debug/libvault_ffi.so"
fi

if [[ ! -f "${LIB_PATH}" ]]; then
    echo "Error: expected compiled library at ${LIB_PATH}" >&2
    exit 1
fi

mkdir -p "${OUT_DIR}"

echo "==> Generating UniFFI Swift bindings into ${OUT_DIR}..."
cargo run --manifest-path "${ROOT_DIR}/Cargo.toml" -p vault-ffi --bin uniffi-bindgen -- \
    generate --library "${LIB_PATH}" --language swift --out-dir "${OUT_DIR}"

echo "==> Generated files:"
ls -lh "${OUT_DIR}"
