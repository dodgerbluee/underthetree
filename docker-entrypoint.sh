#!/bin/sh
# Volumes from earlier versions belong to root. Hand them over once, then run without root.
set -e
if [ "$(id -u)" = 0 ]; then
  data="${DATA_DIR:-/data}"
  mkdir -p "$data"
  # Not everything mounted here may allow a change of owner, so let the app report what it cannot open.
  # The data folder itself may be a link. Links inside it are not followed.
  data=$(readlink -f "$data")
  find "$data" ! -user app -exec chown -h app:app {} + || echo "Could not take ownership of everything in $data" >&2
  exec su-exec app "$0" "$@"
fi
exec /usr/local/bin/christmas "$@"
