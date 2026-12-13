#!/bin/bash
set -euo pipefail
[[ $EUID == 0 && $# == 0 ]] || { echo 'Usage: sudo bash install.sh' >&2; exit 2; }
src=$(dirname "$(realpath "$0")")
base=/opt/gzu-preview
docker compose version
PREVIEW_IMAGE=gzu-preview-local:check docker compose -p gzu-preview -f "$src/compose.yaml" config -q
install -d -o root -g root -m 0755 "$base"
exec 9>"$base/.lock"
flock -n 9
install -o root -g root -m 0644 "$src/compose.yaml" "$base/compose.yaml"
install -o root -g root -m 0755 "$src/check.sh" "$base/check"
install -o root -g root -m 0755 "$src/release.sh" /usr/local/sbin/gzu-preview-release
echo 'Installed Docker preview receiver. No containers changed.'
