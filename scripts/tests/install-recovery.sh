#!/usr/bin/env bash
# Exercise the generated installers without root privileges or host services.
set -euo pipefail
root="$(mktemp -d)"
trap 'rm -rf "$root"' EXIT
export root

# Neither an old Admin API nor a different running version is ready.
(
  # shellcheck source=services/readiness.bash.in
  source "$(dirname "${BASH_SOURCE[0]}")/../../services/readiness.bash.in"
  ADMIN_STATUS_URL=http://127.0.0.1:18090/api/ready
  export ADMIN_STATUS_URL
  sleep() { :; }
  curl() { printf '%s\n%s' "$response" "$code"; }
  code=200
  for response in '{}' '{"ready":true,"version":"v1"}' '{"ready":false,"version":"v2"}'; do
    if wait_for_admin v2; then exit 1; fi
  done
  response='{"ready":true,"version":"v2"}'
  code=503
  if wait_for_admin v2; then exit 1; fi
  code=200
  wait_for_admin v2
)

# Only the functions and their initial state are loaded. The child shell needs
# its own errexit and EXIT trap, including for a failure inside backup_path.
for script in "$@"; do
  awk '/^# @INSTALL_RECOVERY@/ {copying=1; next}
       copying && /^(install_missing_dependencies$|require_file )/ {exit}
       copying {print}' "$script" | sed 's|/sbin/pfctl|fake_pfctl|g' > "$root/functions"
  grep -q '^begin_install$' "$script"
  grep -q '^INSTALL_COMMITTED=true$' "$script"
  for scenario in success stop backup corrupt db-copy interrupted replace register startup inactive recovery-failed; do
    export scenario
    dir="$(mktemp -d "$root/case.XXXXXX")"
    export dir
    rc=0
    bash -eu -o pipefail >"$dir/log" 2>&1 <<'RUN' || rc=$?
source "$root/functions"
export TMPDIR="$dir"

# Use a real temporary directory, explicitly inside this case, and record the
# exact path even if begin_install fails before it returns.
mktemp() {
  if [[ $# == 1 && $1 == -d ]]; then
    local backup
    backup="$(command mktemp -d "$dir/backup.XXXXXX")" || return 1
    printf '%s\n' "$backup" > "$dir/backup-dir" || return 1
    printf '%s\n' "$backup"
  else
    command mktemp "$@"
  fi
}

INSTALL_DIR="$dir/installed application"
mkdir "$INSTALL_DIR"
APP=gateway
BIN_SRC="$dir/candidate"
CONFIG_PATH="$dir/config"
SERVER_CA_PATH="$dir/ca"
CLIENT_CERT_PATH="$dir/cert"
CLIENT_KEY_PATH="$dir/key"
DB_PATH="$dir/gateway.sqlite3"
SERVICE_NAME=main
UPDATE_TIMER_NAME=timer
UPDATE_SERVICE_NAME=update
JOURNALD_SERVICE_NAME=journal
SERVICE_PATH="$dir/unit"
UPDATE_TIMER_PATH="$dir/timer-unit"
UPDATE_SERVICE_PATH="$dir/update-unit"
JOURNALD_CONFIG_PATH="$dir/journald"
LAUNCHD_LABEL=main
UPDATE_LAUNCHD_LABEL=timer
PLIST_PATH="$dir/main.plist"
UPDATE_PLIST_PATH="$dir/timer.plist"
PF_CONF="$dir/pf.conf"
PF_ANCHOR_PATH="$dir/pf.anchor"

echo old > "$INSTALL_DIR/$APP"
echo db > "$DB_PATH"
echo hot > "$DB_PATH-journal"
echo original > "$CLIENT_KEY_PATH"
echo active > "$dir/timer"
echo active > "$dir/main"
MAIN_WAS_ACTIVE=true
MAIN_WAS_LOADED=true
UPDATE_TIMER_WAS_ACTIVE=true
UPDATE_WAS_LOADED=true
JOURNALD_WAS_ACTIVE=false
if [[ $scenario == inactive ]]; then
  MAIN_WAS_ACTIVE=false
  MAIN_WAS_LOADED=false
  echo inactive > "$dir/main"
fi
EXPECTED_VERSION=v2
wait_for_admin() { [[ -z $1 && $(cat "$INSTALL_DIR/$APP") == old && $(cat "$dir/main") == active ]]; }
unit_enabled() { return 1; }
unit_state() {
  if [[ -f "$dir/$1" && $(cat "$dir/$1") == active ]]; then echo true; else echo false; fi
}
job_loaded() { unit_state "$1"; }
stop_unit() {
  echo inactive > "$dir/$1"
  [[ $scenario != stop || $1 != main ]]
}
unload_job() { stop_unit "$1"; }
systemctl() {
  if [[ $1 == start ]]; then echo active > "$dir/$2"; fi
}
launchctl() {
  if [[ $1 == bootstrap ]]; then echo active > "$dir/$(basename "$3" .plist)"; fi
}
fake_pfctl() { :; }
cp() {
  if [[ $scenario == backup && $3 == "$BACKUP_DIR/app" ]]; then return 1; fi
  if [[ $scenario == db-copy && $3 == "$BACKUP_DIR/gateway-db-journal" ]]; then return 1; fi
  if [[ $scenario == recovery-failed && $2 == "$BACKUP_DIR/app" ]]; then return 1; fi
  command cp "$@" || return 1
  if [[ $scenario == corrupt && $3 == "$BACKUP_DIR/gateway-db" ]]; then echo damaged > "$3"; fi
}
begin_install
echo replaced > "$dir/mutated"
echo new > "$INSTALL_DIR/$APP"
if [[ $scenario == replace ]]; then exit 1; fi
echo migrated > "$DB_PATH"
rm "$DB_PATH-journal"
echo candidate > "$DB_PATH-wal"
echo new > "$CLIENT_KEY_PATH"
if [[ $scenario == register ]]; then exit 1; fi
echo active > "$dir/main"
case $scenario in
  interrupted) kill -TERM "$$" ;;
  success) INSTALL_COMMITTED=true ;;
  *) wait_for_admin "$EXPECTED_VERSION" ;;
esac
RUN
    if ! IFS= read -r backup_dir < "$dir/backup-dir" || [[ -z $backup_dir ]]; then
      echo "Missing backup directory record: $script / $scenario" >&2
      cat "$dir/log" >&2
      exit 1
    fi
    if [[ $scenario == success ]]; then
      [[ $rc == 0 && $(cat "$dir/installed application/gateway") == new ]]
    else
      [[ $rc != 0 ]] || { cat "$dir/log"; exit 1; }
      case $scenario in
        stop|backup|corrupt|db-copy) [[ ! -e "$dir/mutated" ]] ;;
        *) [[ -f "$dir/mutated" ]] ;;
      esac
      if [[ $scenario == recovery-failed ]]; then
        if ! grep -Fxq "ERROR: Recovery incomplete. Backups retained at $backup_dir" "$dir/log" ||
           ! printf 'old\n' | cmp -s - "$backup_dir/app" ||
           ! printf 'db\n' | cmp -s - "$backup_dir/gateway-db"; then
          echo "Incomplete recovery did not retain verified backups: $script" >&2
          cat "$dir/log" >&2
          exit 1
        fi
        continue
      fi
      grep -q 'Previous service state recovered' "$dir/log" || { cat "$dir/log"; exit 1; }
      [[ $(cat "$dir/installed application/gateway") == old && $(cat "$dir/key") == original ]]
      [[ $(cat "$dir/gateway.sqlite3") == db && $(cat "$dir/gateway.sqlite3-journal") == hot ]]
      [[ ! -e "$dir/gateway.sqlite3-wal" && $(cat "$dir/timer") == active ]]
      if [[ $scenario == inactive ]]; then
        [[ $(cat "$dir/main") == inactive ]]
      else
        [[ $(cat "$dir/main") == active ]]
      fi
    fi
    if [[ -e "$backup_dir" || -L "$backup_dir" ]]; then
      echo "Unexpected retained backup: $script / $scenario: $backup_dir" >&2
      exit 1
    fi
  done
  echo "Installer recovery passed for $script"
done
