#!/usr/bin/env bash
# model-preflight.sh — ask each hive, before any session/container starts,
# whether it accepts the contributor's model + reasoning effort (#9).
#
# Sourced, not executed: hive_model_preflight is the only public function.
#   hive_model_preflight <hubs-csv> <backend> <model> <effort>
# Returns 0 to continue, 1 to refuse (every reachable hive refused).
# Fail-open: an unreachable hive, an old hive without the endpoint (404), or
# an unparsable answer prints a NOTE and never blocks the launch — the
# connect-time gate in the relay remains authoritative (#24108 semantics live
# server-side in checkModelAllowed/checkEffortAllowed; this file only asks).
# Refusals print to stderr so they are visible in the terminal `just` ran in,
# both on the host and inside the container.

_hive_model_preflight_trim() {
  local s=$1
  s=${s#"${s%%[![:space:]]*}"}
  s=${s%"${s##*[![:space:]]}"}
  printf '%s' "$s"
}

# Derive the https model-check URL from a contributor WS hub URL, mirroring
# hub_knowledge_export_base in lib/knowledge-export.sh.
_hive_model_preflight_url() {
  local hub=$1 model=$2 backend=$3 effort=$4 base
  base=$(_hive_model_preflight_trim "$hub")
  case $base in
    wss://*) base="https://${base#wss://}" ;;
    ws://*)  base="http://${base#ws://}" ;;
  esac
  base=${base%/}
  case $base in
    */contribute) base=${base%/contribute} ;;
  esac
  base=${base%/}
  if command -v jq >/dev/null 2>&1; then
    model=$(jq -rn --arg v "$model" '$v|@uri')
    backend=$(jq -rn --arg v "$backend" '$v|@uri')
    effort=$(jq -rn --arg v "$effort" '$v|@uri')
  fi
  printf '%s/api/contribute/model-check?model=%s&backend=%s&effort=%s' \
    "$base" "$model" "$backend" "$effort"
}

# Echo "<accepted>|<reason>|<names-joined>|<floor>|<request-url>" for a
# model-check JSON body. Names come from accepted_model_names, falling back
# to accepted_models. Empty output fields when absent.
_hive_model_preflight_parse() {
  local body=$1
  if command -v jq >/dev/null 2>&1; then
    printf '%s' "$body" | jq -r '
      [ (.accepted // false | tostring),
        (.reason // ""),
        ((.accepted_model_names // .accepted_models // []) | if type == "array" then join(", ") else tostring end),
        (.min_reasoning_effort // ""),
        (.model_request_url // "") ] | join("|")' 2>/dev/null || true
    return 0
  fi
  local accepted="" reason="" names="" floor="" requrl="" blob=""
  printf '%s' "$body" | grep -q '"accepted":true' && accepted=true
  printf '%s' "$body" | grep -q '"accepted":false' && accepted=false
  reason=$(printf '%s' "$body" | sed -n 's/.*"reason"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n 1)
  floor=$(printf '%s' "$body" | sed -n 's/.*"min_reasoning_effort"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n 1)
  requrl=$(printf '%s' "$body" | sed -n 's/.*"model_request_url"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n 1)
  blob=$(printf '%s' "$body" | sed -n 's/.*"accepted_model_names"[[:space:]]*:[[:space:]]*\[\([^]]*\)\].*/\1/p' | head -n 1)
  if [ -z "$blob" ]; then
    blob=$(printf '%s' "$body" | sed -n 's/.*"accepted_models"[[:space:]]*:[[:space:]]*\[\([^]]*\)\].*/\1/p' | head -n 1)
  fi
  if [ -n "$blob" ]; then
    names=$(printf '%s' "$blob" | grep -o '"[^"]*"' | tr -d '"' | paste -sd ',' - | sed 's/,/, /g')
  fi
  printf '%s|%s|%s|%s|%s' "$accepted" "$reason" "$names" "$floor" "$requrl"
}

_hive_model_preflight_print_refusal() {
  local hub=$1 reason=$2 names=$3 floor=$4 requrl=$5 backend=$6 model=$7 effort=$8 multi=$9
  if [ "$multi" = "1" ]; then
    printf 'Hive: %s\n' "$hub" >&2
  fi
  case $reason in
    model_not_reported)
      printf '✗ This hive requires a model to be set (AGENT_MODEL). The contributor was not started.\n' >&2
      ;;
    effort_below_minimum|effort_unknown)
      printf '✗ This hive does not accept reasoning effort "%s" for backend "%s" (minimum: %s). The contributor was not started.\n' \
        "$effort" "$backend" "$floor" >&2
      ;;
    *)
      printf '✗ This hive does not accept the model "%s". The contributor was not started.\n' "$model" >&2
      ;;
  esac
  printf '\n' >&2
  if [ -n "$names" ]; then
    printf '  Accepted models: %s\n' "$names" >&2
  fi
  if [ -n "$floor" ]; then
    printf '  Minimum reasoning effort: %s\n' "$floor" >&2
  fi
  printf '\n' >&2
  case $reason in
    effort_below_minimum|effort_unknown)
      printf '  Switch effort: export AGENT_REASONING_EFFORT=<effort>   then run the command again.\n' >&2
      ;;
    *)
      printf '  Switch model:  export AGENT_MODEL=<model>   then run the command again.\n' >&2
      ;;
  esac
  if [ -n "$requrl" ]; then
    printf '  Want to use a different model? Put in a request with a maintainer: %s\n' "$requrl" >&2
  fi
}

hive_model_preflight() {
  local hubs_csv=${1:-} backend=${2:-} model=${3:-} effort=${4:-}
  if [ -z "$(_hive_model_preflight_trim "$hubs_csv")" ]; then
    return 0
  fi
  local -a hubs=()
  local IFS=','
  read -ra hubs <<< "$hubs_csv"
  unset IFS
  local multi=0
  [ "${#hubs[@]}" -gt 1 ] && multi=1
  local any_accepted=0 reachable=0
  local -a r_hub=() r_reason=() r_names=() r_floor=() r_url=()
  local hub url body parsed accepted reason names floor requrl
  local i
  for hub in "${hubs[@]}"; do
    hub=$(_hive_model_preflight_trim "$hub")
    [ -z "$hub" ] && continue
    url=$(_hive_model_preflight_url "$hub" "$model" "$backend" "$effort")
    body=$(curl -sf --max-time "${MODEL_PREFLIGHT_MAX_TIME:-5}" "$url" 2>/dev/null) || body=""
    if [ -z "$body" ]; then
      printf 'NOTE: could not reach hive %s to check model acceptance; continuing (the connect-time check still applies).\n' "$hub" >&2
      continue
    fi
    parsed=$(_hive_model_preflight_parse "$body")
    IFS='|' read -r accepted reason names floor requrl <<< "$parsed"
    if [ "$accepted" != "true" ] && [ "$accepted" != "false" ]; then
      printf 'NOTE: hive %s returned an unreadable model-check answer; continuing (the connect-time check still applies).\n' "$hub" >&2
      continue
    fi
    reachable=$((reachable + 1))
    if [ "$accepted" = "true" ]; then
      any_accepted=1
    else
      r_hub+=("$hub"); r_reason+=("$reason"); r_names+=("$names")
      r_floor+=("$floor"); r_url+=("$requrl")
    fi
  done
  if [ "$any_accepted" = "1" ]; then
    for ((i = 0; i < ${#r_hub[@]}; i++)); do
      printf 'NOTE: %s does not accept model "%s"; continuing because another hive accepts it.\n' \
        "${r_hub[$i]}" "$model" >&2
    done
    return 0
  fi
  if [ "$reachable" -eq 0 ]; then
    return 0
  fi
  for ((i = 0; i < ${#r_hub[@]}; i++)); do
    _hive_model_preflight_print_refusal "${r_hub[$i]}" "${r_reason[$i]}" \
      "${r_names[$i]}" "${r_floor[$i]}" "${r_url[$i]}" \
      "$backend" "$model" "$effort" "$multi"
    printf '\n' >&2
  done
  return 1
}
