#!/usr/bin/env bash
# Contract tests for the contributor model/effort preflight (#9):
# bin/lib/model-preflight.sh against a stub curl, plus bin/contributor-agent.sh
# refusing end-to-end before tmux. Hermetic: no network, no real hub.
#
# Run: bash bin/contributor-model-preflight.test.sh

set -uo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
WORK_DIR="${ROOT_DIR}/.contributor-model-preflight-test-work-$$"
STUB_BIN="${WORK_DIR}/stub-bin"
HOME_DIR="${WORK_DIR}/home"
TMUX_LOG="${WORK_DIR}/tmux.log"
FAILURES=0

cleanup() { rm -rf "$WORK_DIR"; }
trap cleanup EXIT

mkdir -p "$STUB_BIN" "$HOME_DIR" "${WORK_DIR}/empty-entrypoint.d"

# Stub curl: behaviour keyed by hub host in the URL; the refusing hub also
# keys on the query string (empty model / low effort) like the real endpoint.
cat >"${STUB_BIN}/curl" <<'STUB'
#!/usr/bin/env bash
url="${!#}"
case "$url" in
  *refusing.example*)
    case "$url" in
      *"model=&"*)
        printf '%s' '{"accepted":false,"reason":"model_not_reported","model":"","backend":"claude","effort":"","accepted_models":["claude-sonnet-4-5"],"accepted_model_names":["Claude Sonnet 4.5"],"min_reasoning_effort":"medium","model_request_url":"https://example.test/request"}'
        ;;
      *"effort=low"*)
        printf '%s' '{"accepted":false,"reason":"effort_below_minimum","model":"claude-sonnet-4-5","backend":"claude","effort":"low","accepted_models":["claude-sonnet-4-5"],"accepted_model_names":["Claude Sonnet 4.5"],"min_reasoning_effort":"medium","model_request_url":"https://example.test/request"}'
        ;;
      *)
        printf '%s' '{"accepted":false,"reason":"model_not_accepted","model":"bad-model","backend":"claude","effort":"high","accepted_models":["claude-sonnet-4-5"],"accepted_model_names":["Claude Sonnet 4.5","GPT-5 Codex"],"min_reasoning_effort":"medium","model_request_url":"https://example.test/request"}'
        ;;
    esac
    ;;
  *accepting.example*)
    printf '%s' '{"accepted":true,"reason":"","model":"bad-model","backend":"claude","effort":"high","accepted_models":["claude-sonnet-4-5"],"accepted_model_names":["Claude Sonnet 4.5"],"min_reasoning_effort":"medium","model_request_url":"https://example.test/request"}'
    ;;
  *down.example*)
    exit 7
    ;;
  *)
    exit 22
    ;;
esac
STUB
chmod +x "${STUB_BIN}/curl"

cat >"${STUB_BIN}/tmux" <<'STUB'
#!/usr/bin/env bash
printf '%s\n' "$*" >>"${TMUX_LOG:?}"
STUB
chmod +x "${STUB_BIN}/tmux"

export TMUX_LOG

run_helper() {
  env -i PATH="${STUB_BIN}:/usr/bin:/bin" HOME="$HOME_DIR" MODEL_PREFLIGHT_MAX_TIME=2 \
    bash -c 'source "$1"; shift; hive_model_preflight "$@"' _ \
    "${ROOT_DIR}/bin/lib/model-preflight.sh" "$@" 2>&1
}

check() { # name condition-output...
  local name=$1; shift
  if "$@"; then
    echo "ok: ${name}"
  else
    echo "FAIL: ${name}" >&2
    FAILURES=$((FAILURES + 1))
  fi
}

contains() { [[ "$1" == *"$2"* ]]; }

# 1. Refused model: exit 1 + exact issue-#9 terminal block.
rc=0; out=$(run_helper "wss://refusing.example/contribute" claude bad-model high) || rc=$?
[[ $rc -eq 1 ]] || { echo "FAIL: refused model rc=${rc} out=${out}" >&2; FAILURES=$((FAILURES+1)); }
check "refused model message" contains "$out" '✗ This hive does not accept the model "bad-model". The contributor was not started.'
check "refused model accepted list" contains "$out" 'Accepted models: Claude Sonnet 4.5, GPT-5 Codex'
check "refused model switch line" contains "$out" 'Switch model:'
check "refused model request url" contains "$out" 'https://example.test/request'

# 2. Accepted model: exit 0.
rc=0; out=$(run_helper "wss://accepting.example/contribute" claude bad-model high) || rc=$?
[[ $rc -eq 0 ]] || { echo "FAIL: accepted model rc=${rc} out=${out}" >&2; FAILURES=$((FAILURES+1)); }

# 3. Two hives, one refuses: continue, naming the refusing hive.
rc=0; out=$(run_helper "wss://refusing.example/contribute,wss://accepting.example/contribute" claude bad-model high) || rc=$?
[[ $rc -eq 0 ]] || { echo "FAIL: two-hive rc=${rc} out=${out}" >&2; FAILURES=$((FAILURES+1)); }
check "two-hive NOTE names refusing hub" contains "$out" 'NOTE: wss://refusing.example/contribute does not accept model "bad-model"; continuing because another hive accepts it.'

# 4. Unreachable hive (curl exit 7): fail-open NOTE, exit 0.
rc=0; out=$(run_helper "wss://down.example/contribute" claude bad-model high) || rc=$?
[[ $rc -eq 0 ]] || { echo "FAIL: unreachable rc=${rc} out=${out}" >&2; FAILURES=$((FAILURES+1)); }
check "unreachable NOTE" contains "$out" 'NOTE: could not reach hive wss://down.example/contribute'

# 5. Empty model refused: exit 1 + model-must-be-set wording.
rc=0; out=$(run_helper "wss://refusing.example/contribute" claude "" high) || rc=$?
[[ $rc -eq 1 ]] || { echo "FAIL: empty model rc=${rc} out=${out}" >&2; FAILURES=$((FAILURES+1)); }
check "empty model message" contains "$out" '✗ This hive requires a model to be set (AGENT_MODEL). The contributor was not started.'

# 6. Effort below floor: exit 1 + effort wording with minimum.
rc=0; out=$(run_helper "wss://refusing.example/contribute" claude claude-sonnet-4-5 low) || rc=$?
[[ $rc -eq 1 ]] || { echo "FAIL: effort rc=${rc} out=${out}" >&2; FAILURES=$((FAILURES+1)); }
check "effort message" contains "$out" '✗ This hive does not accept reasoning effort "low" for backend "claude" (minimum: medium). The contributor was not started.'
check "effort minimum line" contains "$out" 'Minimum reasoning effort: medium'
check "effort switch line" contains "$out" 'Switch effort:'

# 7. contributor-agent.sh end-to-end: refused before tmux ever runs.
rc=0
out=$(env -i PATH="${STUB_BIN}:/usr/bin:/bin" HOME="$HOME_DIR" TMUX_LOG="$TMUX_LOG" \
  HIVE_REGISTRATION_TOKEN=test-token HIVE_HUB="wss://refusing.example/contribute" \
  AGENT_BACKEND=claude AGENT_MODEL=bad-model AGENT_REASONING_EFFORT=high \
  HIVE_ENTRYPOINT_HOOK_DIR="${WORK_DIR}/empty-entrypoint.d" \
  bash "${ROOT_DIR}/bin/contributor-agent.sh" 2>&1) || rc=$?
[[ $rc -eq 1 ]] || { echo "FAIL: agent.sh rc=${rc} out=${out}" >&2; FAILURES=$((FAILURES+1)); }
check "agent.sh refusal message" contains "$out" '✗ This hive does not accept the model "bad-model". The contributor was not started.'
if [[ -s "$TMUX_LOG" ]]; then
  echo "FAIL: tmux was invoked despite refusal: $(cat "$TMUX_LOG")" >&2
  FAILURES=$((FAILURES + 1))
else
  echo "ok: agent.sh refused before tmux"
fi

if [[ $FAILURES -ne 0 ]]; then
  echo "${FAILURES} model-preflight check(s) failed" >&2
  exit 1
fi
echo "all model-preflight checks passed"
