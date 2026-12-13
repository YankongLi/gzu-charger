#!/bin/bash
set -euo pipefail
export PATH=/usr/sbin:/usr/bin:/sbin:/bin LC_ALL=C
umask 077
cd /opt/gzu-preview
exec 9>.lock
flock -n 9 || { echo 'Preview deploy in progress' >&2; exit 1; }
compose=(docker compose --env-file /dev/null -p gzu-preview -f compose.yaml)
current= previous= changed=false
if [[ -e images ]]; then
  read -r current previous < images
  [[ -n $current ]]
fi
auth=$(mktemp -d /run/gzu-ghcr.XXXXXXXX)
export DOCKER_CONFIG=$auth

start() {
  PREVIEW_IMAGE=$1 "${compose[@]}" up -d --no-build --pull never --wait --wait-timeout 40 && ./check
}
finish() {
  local result=$?
  trap - EXIT HUP INT TERM
  unset DOCKER_CONFIG
  rm -f -- "$auth/config.json" images.new
  rmdir "$auth" || true
  if [[ $changed == true ]]; then
    result=1
    if [[ -n $current ]]; then
      echo 'Preview failed; restoring last verified image' >&2
      start "$current" || { echo 'Rollback failed' >&2; exit 2; }
    else
      PREVIEW_IMAGE=$candidate "${compose[@]}" down
    fi
  fi
  exit "$result"
}
trap finish EXIT
trap 'exit 1' HUP INT TERM

case ${1:-publish} in
  publish)
    # SSH can supply only a digest, a GitHub actor and a short-lived read token.
    IFS= read -rt 15 -n 72 digest
    [[ $digest =~ ^sha256:[0-9a-f]{64}$ ]]
    IFS= read -rt 15 -n 128 actor
    [[ $actor =~ ^[A-Za-z0-9][A-Za-z0-9_-]*(\[bot\])?$ ]]
    IFS= read -rt 15 -n 4096 token
    [[ -n $token && -s repository ]]
    read -r repo < repository
    [[ $repo =~ ^ghcr\.io/[a-z0-9][a-z0-9-]*/[a-z0-9][a-z0-9._-]*$ ]]
    candidate="$repo@$digest"
    printf '%s' "$token" | timeout 30 docker login ghcr.io -u "$actor" --password-stdin
    unset token
    PREVIEW_IMAGE=$candidate timeout 180 "${compose[@]}" pull preview
    rm -f -- "$auth/config.json"
    ;;
  rollback)
    [[ -n $previous ]] || { echo 'No previous image' >&2; exit 1; }
    candidate=$previous
    ;;
  local)
    # Admin only; the SSH sudoers rule forbids arguments.
    candidate=${2:-}
    [[ $candidate =~ ^gzu-preview-local:[a-z0-9][a-z0-9._-]+$ ]]
    ;;
  *) exit 2 ;;
esac
docker image inspect "$candidate" >/dev/null
if [[ -n $current ]]; then docker image inspect "$current" >/dev/null; fi
if [[ $candidate == "$current" ]]; then
  start "$candidate"
  exit 0
fi
printf '%s %s\n' "$candidate" "$current" > images.new
changed=true
start "$candidate"
trap '' HUP INT TERM
mv -Tf images.new images
changed=false
printf 'Preview running: %s\n' "$candidate"
