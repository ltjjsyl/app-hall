#!/usr/bin/env bash
set -euo pipefail

# Builds an APFS CoW-ready macOS Sequoia Kiosk Golden Image for Tart VM sandboxing.
# Note: Per Apple macOS SLA, each physical Mac host runs at most 2 concurrent macOS VMs.

BASE_IMAGE="${BASE_IMAGE:-ghcr.io/cirruslabs/macos-sequoia-base:latest}"
GOLDEN_NAME="${GOLDEN_NAME:-apphall-sequoia-kiosk-15.2}"

echo "[1/3] Pulling base Apple Silicon macOS image (${BASE_IMAGE})..."
tart pull "${BASE_IMAGE}"

echo "[2/3] Cloning CoW image -> ${GOLDEN_NAME} and configuring 1280x800 HiDPI compact display..."
tart clone "${BASE_IMAGE}" "${GOLDEN_NAME}"
tart set "${GOLDEN_NAME}" --cpu 4 --memory 8192 --display 1280x800

echo "[3/3] Golden image ${GOLDEN_NAME} ready."
echo "Next: copy /usr/local/bin/mac-streamer into the VM LaunchAgents and grant Screen Recording + Accessibility TCC permissions once in the golden image."
