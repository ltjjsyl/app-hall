#!/usr/bin/env bash
set -euo pipefail

if [[ "$(uname -s)" != "Darwin" ]]; then
    echo "Note: build-xcframework.sh requires macOS with Xcode & Apple Rust targets installed." >&2
    echo "On Linux CI, run ./scripts/generate-swift-bindings.sh and ./scripts/verify-all.sh instead." >&2
    exit 1
fi

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"
APPLE_DIR="${ROOT_DIR}/apple"
GEN_DIR="${APPLE_DIR}/Generated"
XCFRAMEWORK_OUT="${APPLE_DIR}/Frameworks/OneVaultFFI.xcframework"
STAGE_DIR="${ROOT_DIR}/target/xcframework-stage"

TARGETS=(
    "aarch64-apple-darwin"
    "x86_64-apple-darwin"
    "aarch64-apple-ios"
    "aarch64-apple-ios-sim"
    "x86_64-apple-ios"
)

echo "==> Ensuring Apple Rust targets are installed..."
rustup target add "${TARGETS[@]}"

echo "==> Compiling release static libraries for macOS & iOS..."
for target in "${TARGETS[@]}"; do
    cargo build --manifest-path "${ROOT_DIR}/Cargo.toml" \
        -p vault-ffi --release --features bundled-sqlite --target "${target}"
done

"${SCRIPT_DIR}/generate-swift-bindings.sh"

rm -rf "${STAGE_DIR}" "${XCFRAMEWORK_OUT}"
mkdir -p "${STAGE_DIR}/macos" "${STAGE_DIR}/ios-sim" "${STAGE_DIR}/headers" "${APPLE_DIR}/Frameworks"

cp "${GEN_DIR}/vault_ffiFFI.h" "${STAGE_DIR}/headers/"
cat > "${STAGE_DIR}/headers/module.modulemap" << 'EOF'
module vault_ffiFFI {
    header "vault_ffiFFI.h"
    export *
}
EOF

echo "==> Creating universal fat static libraries via lipo..."
lipo -create \
    "${ROOT_DIR}/target/aarch64-apple-darwin/release/libvault_ffi.a" \
    "${ROOT_DIR}/target/x86_64-apple-darwin/release/libvault_ffi.a" \
    -output "${STAGE_DIR}/macos/libvault_ffi.a"

lipo -create \
    "${ROOT_DIR}/target/aarch64-apple-ios-sim/release/libvault_ffi.a" \
    "${ROOT_DIR}/target/x86_64-apple-ios/release/libvault_ffi.a" \
    -output "${STAGE_DIR}/ios-sim/libvault_ffi.a"

echo "==> Packaging OneVaultFFI.xcframework..."
xcodebuild -create-xcframework \
    -library "${STAGE_DIR}/macos/libvault_ffi.a" -headers "${STAGE_DIR}/headers" \
    -library "${ROOT_DIR}/target/aarch64-apple-ios/release/libvault_ffi.a" -headers "${STAGE_DIR}/headers" \
    -library "${STAGE_DIR}/ios-sim/libvault_ffi.a" -headers "${STAGE_DIR}/headers" \
    -output "${XCFRAMEWORK_OUT}"

echo "==> Successfully packaged ${XCFRAMEWORK_OUT}"
