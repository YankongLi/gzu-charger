#!/bin/bash
set -euo pipefail
[[ $EUID == 0 && $# == 2 && -f $1 ]] || { echo 'Usage: sudo bash authorize.sh preview-key.pub OWNER/REPO' >&2; exit 2; }
repo=${2,,}
[[ $repo =~ ^[a-z0-9][a-z0-9-]*/[a-z0-9][a-z0-9._-]*$ ]]
[[ -x /usr/local/sbin/gzu-preview-release ]]
read -r type key _ < "$1"
[[ $type == ssh-ed25519 && $key =~ ^[A-Za-z0-9+/]+={0,2}$ ]]
printf '%s %s\n' "$type" "$key" | ssh-keygen -l -f - >/dev/null
home=/var/lib/gzu-publish
if ! id gzu-publish >/dev/null 2>&1; then
  useradd --system --no-create-home --home-dir "$home" --shell /bin/sh gzu-publish
fi
[[ $(getent passwd gzu-publish | cut -d: -f6) == "$home" ]]
install -d -o root -g root -m 0755 "$home" "$home/.ssh"
rule=$(mktemp)
trap 'rm -f "$rule"' EXIT
printf '%s\n' 'gzu-publish ALL=(root) NOPASSWD: /usr/local/sbin/gzu-preview-release ""' > "$rule"
visudo -cf "$rule"
install -o root -g root -m 0440 "$rule" /etc/sudoers.d/gzu-preview-publish
printf 'ghcr.io/%s\n' "$repo" > "$rule"
install -o root -g root -m 0644 "$rule" /opt/gzu-preview/repository
printf 'restrict,command="/usr/bin/sudo -n /usr/local/sbin/gzu-preview-release" %s %s\n' "$type" "$key" > "$rule"
install -o root -g root -m 0644 "$rule" "$home/.ssh/authorized_keys"
