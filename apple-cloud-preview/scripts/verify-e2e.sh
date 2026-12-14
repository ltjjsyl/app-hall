#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"
cd "${ROOT_DIR}"

PORT="${VERIFY_PORT:-19090}"
BASE_URL="http://127.0.0.1:${PORT}"
TMP_BIN="$(mktemp -d)"
CP_PID=""
WK_PID=""

cleanup() {
  [[ -n "${WK_PID}" ]] && kill "${WK_PID}" >/dev/null 2>&1 || true
  [[ -n "${CP_PID}" ]] && kill "${CP_PID}" >/dev/null 2>&1 || true
  rm -rf "${TMP_BIN}"
}
trap cleanup EXIT

echo "=================================================================="
echo "[1/8] Running Go Vet & Unit/Integration Tests (with Race Detector)"
echo "=================================================================="
go vet ./...
go test -count=1 -v -race ./...

echo ""
echo "=================================================================="
echo "[2/8] Verifying Native Apple Silicon (darwin/arm64) & Linux Builds"
echo "=================================================================="
GOOS=darwin GOARCH=arm64 go build -o "${TMP_BIN}/mac-worker-darwin-arm64" ./mac-worker/cmd/mac-worker
GOOS=darwin GOARCH=arm64 go build -o "${TMP_BIN}/control-plane-darwin-arm64" ./control-plane/cmd/control-plane
go build -o "${TMP_BIN}/control-plane" ./control-plane/cmd/control-plane
go build -o "${TMP_BIN}/mac-worker" ./mac-worker/cmd/mac-worker
file "${TMP_BIN}/mac-worker-darwin-arm64" || ls -lh "${TMP_BIN}/mac-worker-darwin-arm64"

echo ""
echo "=================================================================="
echo "[3/8] Starting Control Plane & Simulated M4 Pro Worker on :${PORT}"
echo "=================================================================="
"${TMP_BIN}/control-plane" -addr="127.0.0.1:${PORT}" -public-url="${BASE_URL}" -web-dir="${ROOT_DIR}/web" >"${TMP_BIN}/cp.log" 2>&1 &
CP_PID=$!

for _ in {1..30}; do
  if curl -fsS "${BASE_URL}/api/v1/health" >/dev/null 2>&1; then
    break
  fi
  sleep 0.1
done

"${TMP_BIN}/mac-worker" -control-plane="${BASE_URL}" -worker-id="mac-m4pro-e2e" -ios-slots=8 -macos-slots=2 >"${TMP_BIN}/wk.log" 2>&1 &
WK_PID=$!

for _ in {1..30}; do
  HEALTH=$(curl -fsS "${BASE_URL}/api/v1/health")
  WORKERS=$(echo "${HEALTH}" | jq -r '.healthy_mac_workers')
  if [[ "${WORKERS}" == "1" ]]; then
    break
  fi
  sleep 0.1
done
echo "Cluster Health: $(curl -fsS "${BASE_URL}/api/v1/health" | jq -c .)"

echo ""
echo "=================================================================="
echo "[4/8] Triggering Fast Zero-Sign Build & Verifying Build-Run Decoupling"
echo "=================================================================="
NEW_BUILD=$(curl -fsS -X POST "${BASE_URL}/api/v1/builds" \
  -H "Content-Type: application/json" \
  -d '{"app_name":"VerifySwiftUI iOS","bundle_id":"com.apphall.verify","platform":"ios_simulator","repo_url":"https://github.com/ltjjsyl/app-hall.git","branch":"main","scheme":"VerifyApp","use_warm_cache":true}')
BUILD_ID=$(echo "${NEW_BUILD}" | jq -r '.id')
echo "Created Build ID: ${BUILD_ID}"

for _ in {1..40}; do
  BSTATE=$(curl -fsS "${BASE_URL}/api/v1/builds/${BUILD_ID}")
  STATUS=$(echo "${BSTATE}" | jq -r '.status')
  if [[ "${STATUS}" == "ready" ]]; then
    break
  fi
  sleep 0.2
done

BSTATE=$(curl -fsS "${BASE_URL}/api/v1/builds/${BUILD_ID}")
STATUS=$(echo "${BSTATE}" | jq -r '.status')
SLOT_ACTIVE=$(echo "${BSTATE}" | jq -r '.build_slot_active')
ACTIVE_SES=$(curl -fsS "${BASE_URL}/api/v1/health" | jq -r '.active_sessions')

if [[ "${STATUS}" != "ready" || "${SLOT_ACTIVE}" != "false" || "${ACTIVE_SES}" != "0" ]]; then
  echo "FAIL: Build-Run Decoupling check failed (status=${STATUS}, slot_active=${SLOT_ACTIVE}, active_sessions=${ACTIVE_SES})" >&2
  exit 1
fi
echo "PASS: Build ${BUILD_ID} reached READY, build slot released, 0 runtime sessions occupied."

echo ""
echo "=================================================================="
echo "[5/8] Verifying Apple SLA Max-2 macOS Tart VM Quota & iOS Isolation"
echo "=================================================================="
MAC_S1=$(curl -fsS -X POST "${BASE_URL}/api/v1/sessions" -H "Content-Type: application/json" -d '{"build_id":"bld-mac-deskflow"}')
MAC_S1_ID=$(echo "${MAC_S1}" | jq -r '.id')
MAC_S2=$(curl -fsS -X POST "${BASE_URL}/api/v1/sessions" -H "Content-Type: application/json" -d '{"build_id":"bld-mac-deskflow"}')
MAC_S2_ID=$(echo "${MAC_S2}" | jq -r '.id')
echo "Allocated 2 macOS Tart VMs: ${MAC_S1_ID}, ${MAC_S2_ID}"

HTTP_3RD_MAC=$(curl -s -o /dev/null -w "%{http_code}" -X POST "${BASE_URL}/api/v1/sessions" -H "Content-Type: application/json" -d '{"build_id":"bld-mac-deskflow"}')
if [[ "${HTTP_3RD_MAC}" != "429" ]]; then
  echo "FAIL: Expected HTTP 429 on 3rd concurrent macOS VM on single host, got ${HTTP_3RD_MAC}" >&2
  exit 1
fi
echo "PASS: 3rd macOS VM on single Mac host properly blocked (HTTP 429 per Apple 2-VM SLA)."

IOS_S1=$(curl -fsS -X POST "${BASE_URL}/api/v1/sessions" -H "Content-Type: application/json" -d "{\"build_id\":\"${BUILD_ID}\"}")
IOS_S1_ID=$(echo "${IOS_S1}" | jq -r '.id')
LK_TOKEN=$(echo "${IOS_S1}" | jq -r '.livekit_token')
if [[ -z "${IOS_S1_ID}" || "${LK_TOKEN}" != *.*.* ]]; then
  echo "FAIL: Expected valid iOS session and signed LiveKit JWT" >&2
  exit 1
fi
echo "PASS: iOS Simulator session ${IOS_S1_ID} allocated concurrently with valid LiveKit JWT."

echo ""
echo "=================================================================="
echo "[6/8] Verifying Multi-Agent Coders & Closed-Loop Self-Heal -> Hot Reload"
echo "=================================================================="
CODERS_JSON=$(curl -fsS "${BASE_URL}/api/v1/coders")
for pid in claude-code codex antigravity claude-api openai-compatible builtin; do
  if ! echo "${CODERS_JSON}" | jq -e ".providers[] | select(.id == \"${pid}\")" >/dev/null; then
    echo "FAIL: Missing expected coder provider '${pid}' in /api/v1/coders" >&2
    exit 1
  fi
done
echo "PASS: /api/v1/coders exposes claude-code, codex, antigravity, claude-api, openai-compatible & builtin."

FB_CREATED=$(curl -fsS -X POST "${BASE_URL}/api/v1/feedback" \
  -H "Content-Type: application/json" \
  -d "{\"session_id\":\"${IOS_S1_ID}\",\"build_id\":\"${BUILD_ID}\",\"coder_provider\":\"claude-code\",\"comment\":\"把主按钮改成翡翠绿大圆角，文案改为「立即确认」\",\"element_id\":\"btn_pulse_action\",\"simulate_compile_error\":true}")
FB_ID=$(echo "${FB_CREATED}" | jq -r '.id')
echo "Submitted Feedback ID: ${FB_ID} (with simulated compile error to exercise AI self-healing)"

for _ in {1..50}; do
  FB_STATE=$(curl -fsS "${BASE_URL}/api/v1/feedback/${FB_ID}")
  FB_STATUS=$(echo "${FB_STATE}" | jq -r '.status')
  if [[ "${FB_STATUS}" == "hot_reloaded" || "${FB_STATUS}" == "failed" ]]; then
    break
  fi
  sleep 0.2
done

FB_STATE=$(curl -fsS "${BASE_URL}/api/v1/feedback/${FB_ID}")
FB_STATUS=$(echo "${FB_STATE}" | jq -r '.status')
FB_ATTEMPTS=$(echo "${FB_STATE}" | jq -r '.attempts')
FB_REV=$(echo "${FB_STATE}" | jq -r '.revision')
FB_ACCENT=$(echo "${FB_STATE}" | jq -r '.overrides.accent_color')
if [[ "${FB_STATUS}" != "hot_reloaded" || "${FB_ATTEMPTS}" != "2" || "${FB_REV}" != "2" || "${FB_ACCENT}" != "#10b981" ]]; then
  echo "FAIL: Closed-loop verification failed (status=${FB_STATUS}, attempts=${FB_ATTEMPTS}, rev=${FB_REV}, accent=${FB_ACCENT})" >&2
  exit 1
fi

PR_DRAFT=$(curl -fsS -X POST "${BASE_URL}/api/v1/feedback/${FB_ID}/pr")
PR_BRANCH=$(echo "${PR_DRAFT}" | jq -r '.head_branch')
if [[ "${PR_BRANCH}" != preview/* ]]; then
  echo "FAIL: Expected preview/* PR branch, got ${PR_BRANCH}" >&2
  exit 1
fi

RB_RES=$(curl -fsS -X POST "${BASE_URL}/api/v1/sessions/${IOS_S1_ID}/rollback" \
  -H "Content-Type: application/json" -d '{"revision":1}')
RB_REV=$(echo "${RB_RES}" | jq -r '.revision')
if [[ "${RB_REV}" != "1" ]]; then
  echo "FAIL: Expected rollback to revision 1, got ${RB_REV}" >&2
  exit 1
fi
echo "PASS: Closed-loop self-healed in 2 attempts -> hot-reloaded v2 (#10b981) -> PR draft (${PR_BRANCH}) -> rolled back in place to v1."

echo ""
echo "=================================================================="
echo "[7/8] Verifying Ephemeral Sandbox Teardown & Slot Recovery"
echo "=================================================================="
curl -fsS -X DELETE "${BASE_URL}/api/v1/sessions/${MAC_S1_ID}" >/dev/null
curl -fsS -X DELETE "${BASE_URL}/api/v1/sessions/${MAC_S2_ID}" >/dev/null
curl -fsS -X DELETE "${BASE_URL}/api/v1/sessions/${IOS_S1_ID}" >/dev/null

FINAL_HEALTH=$(curl -fsS "${BASE_URL}/api/v1/health")
FREE_MAC=$(echo "${FINAL_HEALTH}" | jq -r '.macos_vm_slots_free')
FREE_IOS=$(echo "${FINAL_HEALTH}" | jq -r '.ios_slots_free')
if [[ "${FREE_MAC}" != "2" || "${FREE_IOS}" != "8" ]]; then
  echo "FAIL: Expected all slots reclaimed (free_mac=${FREE_MAC}/2, free_ios=${FREE_IOS}/8)" >&2
  exit 1
fi
echo "PASS: All ephemeral sandboxes destroyed and 100% capacity restored (iOS 8/8, macOS VM 2/2)."

echo ""
echo "=================================================================="
echo "[8/8] Verifying Web Studio & Mobile Closed-Loop H5/PWA Assets"
echo "=================================================================="
curl -fsS "${BASE_URL}/" | grep -q "feedback-container"
curl -fsS "${BASE_URL}/m.html" | grep -q "btn-ios-feedback"
curl -fsS "${BASE_URL}/js/qrcode-svg.js" | grep -q "renderQRCodeSVG"
curl -fsS "${BASE_URL}/manifest.webmanifest" | grep -q "CloudPreview"
echo "PASS: All Web Studio & Mobile Closed-Loop H5/PWA endpoints verified."
echo ""
echo "ALL 8 END-TO-END VERIFICATION STAGES PASSED SUCCESSFULLY!"
