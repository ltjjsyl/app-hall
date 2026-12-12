#!/usr/bin/env bash
set -euo pipefail

# Provisioning script for an Ubuntu (22.04 / 24.04 x86_64) Worker Node using `anshpay/simbox`.
# Enables Mac-free SwiftUI/iOS ARM64 builds (`xtool` + 3.1 GiB slim SDK), zero-VM iOS Simulators
# (`x86sim` + Vulkan Metal), and 316ms instant-wake macOS KVM guests (`reims-vgpu`).
#
# Compliance notice: Apple's Software License Agreement restricts Xcode/macOS components to
# Apple-branded hardware. Use Ubuntu `simbox` nodes for personal/internal development & testing;
# use physical Mac nodes (`--mode=darwin`) for commercial SaaS or SLA-strict production workloads.

if [[ "$(uname -s)" != "Linux" ]]; then
  echo "ERROR: setup-ubuntu-simbox.sh must be executed on Ubuntu/Linux." >&2
  exit 1
fi

ARCH="$(uname -m)"
if [[ "${ARCH}" != "x86_64" ]]; then
  echo "WARNING: x86sim zero-VM simulators require x86_64 Linux (detected ${ARCH})."
  echo "         On aarch64 Linux, simbox routes macOS 27 through native ARM64 KVM."
fi

SIMBOX_VENV="${SIMBOX_VENV:-/opt/apphall/simbox-venv}"
SIMBOX_WORKSPACE="${SIMBOX_WORKSPACE:-/var/lib/apphall/simbox-jobs}"
SIMBOX_DEVICE="${SIMBOX_DEVICE:-iphone18}"
SIMBOX_PRESET="${SIMBOX_PRESET:-iphone-18-pro}"
SIMBOX_RUNTIME_ID="${SIMBOX_RUNTIME_ID:-24B8117}" # iOS / iPadOS 27.2 runtime
XCODE_XIP="${XCODE_XIP:-}"

echo "[1/6] Checking Python 3.12+, Go, KVM, and Vulkan readiness..."
python3 --version
if [[ -e /dev/kvm ]]; then
  echo "  ✓ /dev/kvm present (KVM acceleration available)"
else
  echo "  ! /dev/kvm not found (zero-VM x86sim still works; macOS KVM requires /dev/kvm)"
fi
if command -v vulkaninfo >/dev/null 2>&1; then
  echo "  ✓ vulkaninfo detected"
else
  echo "  ! vulkaninfo not installed (simbox can fall back to bundled lavapipe CPU Vulkan via --simbox-gpu=cpu)"
fi

sudo mkdir -p "${SIMBOX_WORKSPACE}" "$(dirname "${SIMBOX_VENV}")"
sudo chown -R "${USER}:${USER}" "${SIMBOX_WORKSPACE}" "$(dirname "${SIMBOX_VENV}")"

echo "[2/6] Installing anshpay/simbox into ${SIMBOX_VENV}..."
if [[ ! -d "${SIMBOX_VENV}" ]]; then
  python3 -m venv "${SIMBOX_VENV}"
fi
"${SIMBOX_VENV}/bin/pip" install --upgrade pip
"${SIMBOX_VENV}/bin/pip" install "git+https://github.com/anshpay/simbox.git"
SIMBOX_BIN="${SIMBOX_VENV}/bin/simbox"

echo "[3/6] Installing managed x86sim engine and tuning Linux host..."
"${SIMBOX_BIN}" engine install --backend x86sim
"${SIMBOX_BIN}" host tune --apply || true
"${SIMBOX_BIN}" native status || true

echo "[4/6] Configuring Xcode SDK & Apple Simulator Runtime..."
if [[ -n "${XCODE_XIP}" && -f "${XCODE_XIP}" ]]; then
  echo "  Extracting SimulatorHID / CoreSimulatorBridge & slim 9-platform SDK from ${XCODE_XIP}..."
  "${SIMBOX_BIN}" native setup-xcode --xip "${XCODE_XIP}"
  "${SIMBOX_BIN}" dev setup all --xip "${XCODE_XIP}"
else
  echo "  Skipping Xcode.xip extraction (set XCODE_XIP=/path/to/Xcode.xip and re-run, or use:"
  echo "    ${SIMBOX_BIN} native setup-xcode --xip /path/to/Xcode.xip"
  echo "    ${SIMBOX_BIN} dev setup all --xip /path/to/Xcode.xip)"
fi

if [[ "${FETCH_RUNTIME:-0}" == "1" ]]; then
  echo "[5/6] Fetching Apple Simulator Runtime ${SIMBOX_RUNTIME_ID} and pre-warming ${SIMBOX_DEVICE}..."
  "${SIMBOX_BIN}" native runtime fetch "${SIMBOX_RUNTIME_ID}"
  "${SIMBOX_BIN}" native create "${SIMBOX_DEVICE}" --preset "${SIMBOX_PRESET}" --gpu auto || true
  "${SIMBOX_BIN}" native boot "${SIMBOX_DEVICE}"
  "${SIMBOX_BIN}" turbo freeze "${SIMBOX_DEVICE}"
else
  echo "[5/6] Skipping automatic runtime download (pass FETCH_RUNTIME=1 to download & pre-freeze ${SIMBOX_DEVICE})."
fi

echo "[6/6] Building mac-worker Go daemon (linux/${ARCH})..."
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"
(
  cd "${REPO_ROOT}"
  go build -o /usr/local/bin/mac-worker ./mac-worker/cmd/mac-worker 2>/dev/null || \
    (go build -o "${SIMBOX_VENV}/bin/mac-worker" ./mac-worker/cmd/mac-worker && echo "Installed mac-worker to ${SIMBOX_VENV}/bin/mac-worker")
)

echo ""
echo "Ubuntu simbox Worker Node setup complete!"
echo "Start worker against your Control Plane:"
echo "  mac-worker \\"
echo "    --mode=simbox \\"
echo "    --simbox-bin=${SIMBOX_BIN} \\"
echo "    --simbox-workspace=${SIMBOX_WORKSPACE} \\"
echo "    --simbox-device=${SIMBOX_DEVICE} \\"
echo "    --simbox-gpu=auto \\"
echo "    --control-plane=http://<CONTROL_PLANE_HOST>:8090"
