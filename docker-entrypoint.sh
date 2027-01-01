#!/bin/sh
# Data from earlier versions belongs to root. Hand over the files this app
# writes, by name, then run without root. People keep other things in this folder
# too (a compose file, .env, another container's data), and those never change owner.
# Keep the list under "What the app writes" in step with the app.
set -e
app_user=app
data="${DATA_DIR:-/data}"
database="${DATABASE_PATH:-$data/christmas.db}"
run() { exec /usr/local/bin/christmas "$@"; }

as_app() { su-exec "$app_user" "$@"; }
warn() { echo "WARNING: $*" >&2; }

# own_files DIR NAME...: root's regular files with these names, directly in DIR.
# Links are not followed, and a PostgreSQL folder is never entered.
# sh has no local variables, so nothing below may reuse "dir" or "pattern".
own_files() {
  dir=$1; shift
  if [ -L "$dir" ] || [ ! -d "$dir" ] || [ -e "$dir/PG_VERSION" ]; then return 0; fi
  for pattern; do
    find "$dir" -xdev -mindepth 1 -maxdepth 1 -type f -user 0 -name "$pattern" \
      -exec chown -h "$app_user:$app_user" {} + 2>/dev/null || true
  done
}
# A test file is the only sure check: a read-only disk still looks writable to root.
can_write() {
  as_app sh -c 'f=$(mktemp "$1/.write-XXXXXX") && rm -f "$f"' sh "$1" 2>/dev/null
}

[ "$(id -u)" = 0 ] || run "$@"

mkdir -p "$data" "$(dirname "$database")"
data=$(readlink -f "$data") # The data folder itself may be a link.
folder=$(readlink -f "$(dirname "$database")")
name=$(basename "$database")

# Asked before anything changes owner: under cap_drop ALL, root needs to keep the files.
if ! as_app true 2>/dev/null; then
  warn "this container may not change user, so the app keeps running as root. Allow CHOWN, DAC_OVERRIDE, SETGID and SETUID, or set user: \"10001:10001\" and give it $data."
  run "$@"
fi

# --- What the app writes ---
for dir in "$data" "$folder"; do
  can_write "$dir" || chown -h "$app_user:$app_user" "$dir" 2>/dev/null || true
done
own_files "$folder" "$name" "$name-wal" "$name-shm" "$name-journal" \
  "$name.before-v*" secret.key '.secret-*'
# ---------------------------

for dir in "$data" "$folder"; do
  if ! can_write "$dir"; then
    warn "user $app_user cannot write to $dir, so the app keeps running as root. Give that folder and the app's files in it to user 10001."
    run "$@"
  fi
done
for file in "$folder/$name" "$folder/$name-wal" "$folder/$name-shm" "$folder/secret.key"; do
  if [ -f "$file" ] && ! as_app sh -c '[ -r "$1" ] && : >>"$1"' sh "$file" 2>/dev/null; then
    warn "user $app_user cannot use $file, so the app keeps running as root. Give that file to user 10001."
    run "$@"
  fi
done
exec su-exec "$app_user" /usr/local/bin/christmas "$@"
