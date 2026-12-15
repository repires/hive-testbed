#!/usr/bin/env bash
# Testbed quality gate: checks the files a pull request changes.
# Usage: quality-gate.sh <file-with-changed-paths>   (run from the repo root,
# on the PR merge commit). Writes a summary to $GITHUB_STEP_SUMMARY when set
# and the one-line verdict to gate-verdict.txt.
set -uo pipefail
list=${1:?changed-file list}
summary=${GITHUB_STEP_SUMMARY:-/dev/null}
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
fail=0
reasons=()
note() { echo "$*"; echo "$*" >>"$summary"; }
bad() { fail=1; reasons+=("$1"); note "FAIL: $1"; }

mapfile -t files < <(grep -v '^$' "$list" | while read -r f; do [ -f "$f" ] && echo "$f"; done)
mapfile -t removed < <(grep -v '^$' "$list" | while read -r f; do [ -f "$f" ] || echo "$f"; done)
note "## Testbed quality gate"
note "changed files present: ${#files[@]}, removed: ${#removed[@]}"
if [ "${#files[@]}" -eq 0 ] && [ "${#removed[@]}" -eq 0 ]; then
  bad "empty diff"
fi

js=(); gofiles=(); sh=(); py=(); json=()
for f in "${files[@]}"; do
  case "$f" in
    *.js|*.cjs|*.mjs) js+=("$f") ;;
    *.go) gofiles+=("$f") ;;
    *.sh) sh+=("$f") ;;
    *.py) py+=("$f") ;;
    *.json) json+=("$f") ;;
  esac
done
# A shebang anywhere but line 1 also breaks scripts that node --check accepts as modules.
for f in "${js[@]}"; do
  node --check "$f" 2>$tmp/check.err || bad "node --check $f: $(head -c 300 $tmp/check.err | tr '\n' ' ')"
  if grep -n '^#!' "$f" | grep -qv '^1:'; then bad "$f: shebang not on line 1"; fi
done
for f in "${sh[@]}"; do bash -n "$f" 2>$tmp/check.err || bad "bash -n $f: $(head -c 300 $tmp/check.err | tr '\n' ' ')"; done
for f in "${py[@]}"; do python3 -m py_compile "$f" 2>$tmp/check.err || bad "py_compile $f"; done
for f in "${json[@]}"; do python3 -m json.tool "$f" >/dev/null 2>$tmp/check.err || bad "invalid JSON $f"; done

if [ "${#gofiles[@]}" -gt 0 ]; then
  unformatted=$(gofmt -l "${gofiles[@]}")
  [ -n "$unformatted" ] && bad "gofmt: $(echo $unformatted)"
  # Packages that hold a changed file (module root is src/).
  mapfile -t pkgs < <(for f in "${gofiles[@]}"; do case "$f" in src/*) d=$(dirname "${f#src/}"); echo "./$d";; esac; done | sort -u)
  if [ "${#pkgs[@]}" -gt 0 ]; then
    ( cd src && go build ./... ) >$tmp/build.log 2>&1 || bad "go build ./...: $(tail -c 400 $tmp/build.log | tr '\n' ' ')"
    ( cd src && go vet "${pkgs[@]}" ) >$tmp/vet.log 2>&1 || bad "go vet: $(tail -c 400 $tmp/vet.log | tr '\n' ' ')"
    ( cd src && go test -count=1 -short -timeout 20m "${pkgs[@]}" ) >$tmp/test.log 2>&1 || bad "go test ${pkgs[*]}: $(grep -E -- '^(--- FAIL|FAIL|panic)' $tmp/test.log | head -5 | tr '\n' ' ')"
    note "go packages checked: ${pkgs[*]}"
  fi
fi

if [ "$fail" -eq 0 ]; then
  echo "success|js=${#js[@]} go=${#gofiles[@]} sh=${#sh[@]} py=${#py[@]} json=${#json[@]}" >gate-verdict.txt
  note "PASS"
else
  echo "failure|${reasons[0]}" | head -c 140 >gate-verdict.txt
fi
exit "$fail"
