#!/bin/sh
# Volumes from earlier versions belong to root. Hand them over once, then run without root.
set -e
if [ "$(id -u)" = 0 ]; then
  data="${DATA_DIR:-/data}"
  database="${DATABASE_PATH:-$data/christmas.db}"
  folder=$(dirname "$database")
  mkdir -p "$data" "$folder"
  # Either folder may itself be a link. Links inside them are not followed.
  data=$(readlink -f "$data")
  folder=$(readlink -f "$folder")
  database="$folder/$(basename "$database")"
  {
    find "$data" ! -user app -exec chown -h app:app {} +
    # A database kept elsewhere may share its folder, so only the app's own files change owner.
    for file in "$folder" "$database" "$database"-wal "$database"-shm "$database".before-v* "$folder/secret.key"; do
      if [ -e "$file" ]; then chown -h app:app "$file"; fi
    done
  } 2>/dev/null || true
  usable=yes
  for file in "$folder" "$database" "$database"-wal "$folder/secret.key"; do
    if [ -e "$file" ] && ! su-exec app test -w "$file" 2>/dev/null; then usable=no; fi
  done
  if [ "$usable" = yes ]; then exec su-exec app "$0" "$@"; fi
  echo "Running as root: this container may not give $folder to user 10001 or switch to it. See Deploy in the README." >&2
fi
exec /usr/local/bin/christmas "$@"
