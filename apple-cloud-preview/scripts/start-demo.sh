#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"
cd "${ROOT_DIR}"

PORT="${APPHALL_PORT:-8090}"
BIN_DIR="${ROOT_DIR}/.bin"
mkdir -p "${BIN_DIR}"

echo "[start-demo] Compiling control-plane and mac-worker..."
go build -o "${BIN_DIR}/control-plane" ./control-plane/cmd/control-plane
go build -o "${BIN_DIR}/mac-worker" ./mac-worker/cmd/mac-worker

trap 'kill 0 >/dev/null 2>&1 || true' EXIT INT TERM

"${BIN_DIR}/control-plane" \
  -addr=":${PORT}" \
  -public-url="http://localhost:${PORT}" \
  -web-dir="${ROOT_DIR}/web" &

sleep 0.4

"${BIN_DIR}/mac-worker" \
  -control-plane="http://localhost:${PORT}" \
  -worker-id="mac-m4pro-studio-01" \
  -hostname="mac-mini-m4pro-01.apphall.local" \
  -mode="simulated" \
  -ios-slots=8 \
  -macos-slots=2 &

echo "[start-demo] Cloud Preview Studio running at http://localhost:${PORT}"
echo "[start-demo] Mobile H5/PWA Previewer running at http://localhost:${PORT}/m.html?build=bld-ios-finpulse"
wait
