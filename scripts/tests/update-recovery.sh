#!/usr/bin/env bash
# Exercise the Unix lifecycle in a fresh shell per case with no real supervisor.
set -euo pipefail
lifecycle="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)/services/update-lifecycle.sh.in"

if [[ $# == 0 ]]; then
  for scenario in success inactive stage stop backup corrupt rotate replace hash start health database absent log-only failed-recovery signal; do
    bash "$0" "$scenario"
  done
  exit 0
fi

scenario=$1
root="$(mktemp -d)"
trap 'rm -rf "$root"' EXIT
INSTALL_DIR="$root/install dir"
mkdir "$INSTALL_DIR"
CURRENT_BIN="$INSTALL_DIR/gateway"
DB_PATH="$root/gateway.sqlite3"
echo old > "$CURRENT_BIN"
if [[ $scenario != absent ]]; then
  echo original > "$DB_PATH"
  echo original-journal > "$DB_PATH-journal"
fi
echo active > "$root/state"
if [[ $scenario == inactive ]]; then echo inactive > "$root/state"; fi

# An independent process is important: testing a sourced script in an "if"
# condition would suppress Bash errexit and mask precisely these failures.
export scenario root INSTALL_DIR CURRENT_BIN DB_PATH lifecycle
rc=0
bash -eu -o pipefail >"$root/log" 2>&1 <<'RUN' || rc=$?
CURRENT_SHA=old
EXPECTED_SHA=new
CANDIDATE_VERSION=v1.1.0
extract_version() { echo v1.0.0; }
UPDATE_REQUIRED=true
if [[ $scenario == log-only ]]; then UPDATE_REQUIRED=false; fi
cleanup() { touch "$root/cleaned"; }
gateway_state() { cat "$root/state"; }
stop_gateway() {
  echo inactive > "$root/state"
  echo stop >> "$root/events"
  [[ $scenario != stop ]]
}
stop_after_start() { stop_gateway; }
start_gateway() {
  echo active > "$root/state"
  echo start >> "$root/events"
  if [[ $(cat "$CURRENT_BIN") == new ]]; then
    echo migrated > "$DB_PATH"
    echo modified > "$DB_PATH-journal"
    touch "$DB_PATH-wal"
    if [[ $scenario == database ]]; then : > "$DB_PATH"; fi
    if [[ $scenario == start || $scenario == absent ]]; then return 1; fi
  fi
}
wait_for_admin() {
  if [[ $(cat "$CURRENT_BIN") == new ]]; then
    [[ "$1" == v1.1.0 ]] || return 1
  fi
  [[ $scenario != failed-recovery ]] &&
    [[ $scenario != health || $(cat "$CURRENT_BIN") == old ]]
}
stage_binary() {
  echo new > "$1"
  [[ $scenario != stage ]]
}
sha256_file() {
  if [[ $scenario == hash && $1 == "$CURRENT_BIN" && $(cat "$1") == new ]]; then return 1; fi
  cat "$1"
}
cp() {
  if [[ $scenario == backup && $2 == "$DB_PATH" ]]; then return 1; fi
  command cp "$@"
  if [[ $scenario == corrupt && $2 == "$DB_PATH" ]]; then echo bad > "$3"; fi
}
mv() {
  if [[ $scenario == replace && $2 == */new ]]; then return 1; fi
  command mv "$@"
  if [[ $scenario == signal && $2 == */new ]]; then kill -TERM "$$"; fi
}
rotate_gateway_logs() { [[ $scenario != rotate && $scenario != log-only ]]; }
source "$lifecycle"
RUN

trap 'cat "$root/log" >&2; echo "Failed case: $scenario" >&2' ERR
[[ -f "$root/cleaned" ]]
case "$scenario" in
  success|inactive) [[ $rc == 0 && $(cat "$CURRENT_BIN") == new ]] ;;
  *) [[ $rc != 0 && $(cat "$CURRENT_BIN") == old ]] ;;
esac
if [[ $scenario == inactive ]]; then
  [[ $(cat "$root/state") == inactive ]]
else
  [[ $(cat "$root/state") == active ]]
fi
if [[ $scenario == inactive || $scenario == stage ]]; then
  [[ ! -e "$root/events" ]]
else
  grep -q '^start$' "$root/events"
fi
if [[ $scenario == absent ]]; then
  [[ ! -e "$DB_PATH" && ! -e "$DB_PATH-journal" ]]
elif [[ $scenario != success ]]; then
  [[ $(cat "$DB_PATH") == original && $(cat "$DB_PATH-journal") == original-journal ]]
fi
if [[ $scenario != success ]]; then [[ ! -e "$DB_PATH-wal" ]]; fi
if [[ $scenario == failed-recovery || $scenario == absent ]]; then
  grep -q 'Recovery failed' "$root/log"
  compgen -G "$INSTALL_DIR/.update.*" >/dev/null
else
  ! compgen -G "$INSTALL_DIR/.update.*" >/dev/null || exit 1
fi
echo "PASS $scenario"
