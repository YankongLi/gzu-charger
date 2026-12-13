#!/usr/bin/env bash
set -euo pipefail
url=http://127.0.0.1:${PREVIEW_PORT:-18767}
get() {
  curl --noproxy '*' --fail --silent --show-error --max-time 4 "$@" -o /dev/null
}
# One simulated device is offline by design. /readyz may legitimately return 503.
get --retry 6 --retry-delay 1 --retry-connrefused "$url/livez"
get "$url/"
get "$url/api/places"
get -H 'X-Local-Query: 1' "$url/api/status"
