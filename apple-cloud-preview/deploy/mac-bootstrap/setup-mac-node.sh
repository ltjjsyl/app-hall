#!/usr/bin/env bash
set -euo pipefail

# Provisioning script for an Apple Silicon (M2/M4) Mac mini / Mac Studio Worker Node.
# Prepares APFS CoW warm cache directories, Xcode Compilation Cache, idb, Tart, and mac-streamer.

if [[ "$(uname -s)" != "Darwin" ]]; then
  echo "ERROR: setup-mac-node.sh must be executed on macOS (Apple Silicon)." >&2
  exit 1
fi

FAST_ROOT="${FAST_ROOT:-/Volumes/FastNVMe}"
mkdir -p "${FAST_ROOT}/WarmCache" "${FAST_ROOT}/Jobs" "${FAST_ROOT}/XcodeCompilationCache"

echo "[1/5] Verifying Xcode toolchain..."
xcodebuild -version

echo "[2/5] Installing Cirrus Labs Tart (Virtualization.framework CLI) & Facebook idb..."
if ! command -v tart >/dev/null 2>&1; then
  brew install cirruslabs/cli/tart
fi
if ! command -v idb >/dev/null 2>&1; then
  brew tap facebook/fb
  brew install idb-companion
  pip3 install fb-idb
fi

echo "[3/5] Pre-warming base iOS Simulator template..."
if ! xcrun simctl list devices | grep -q "booted-template-iphone16pro"; then
  RUNTIME=$(xcrun simctl list runtimes -j | python3 -c "import sys,json; r=json.load(sys.stdin)['runtimes']; print([x['identifier'] for x in r if 'iOS' in x['name']][-1])")
  xcrun simctl create "booted-template-iphone16pro" "iPhone 16 Pro" "${RUNTIME}"
fi

echo "[4/5] Building native mac-streamer (ScreenCaptureKit + VideoToolbox)..."
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"
(
  cd "${REPO_ROOT}/mac-streamer"
  swift build -c release
  sudo cp .build/release/mac-streamer /usr/local/bin/mac-streamer
)

echo "[5/5] Building mac-worker Go daemon (darwin/arm64)..."
(
  cd "${REPO_ROOT}"
  GOOS=darwin GOARCH=arm64 go build -o /usr/local/bin/mac-worker ./mac-worker/cmd/mac-worker
)

echo "Mac Worker Node setup complete. Start with:"
echo "  /usr/local/bin/mac-worker --mode=darwin --control-plane=http://<CONTROL_PLANE_HOST>:8090"
