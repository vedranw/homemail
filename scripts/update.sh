#!/bin/bash
# Updates HomeMail to the newest release. It lives in the folder of
# docker-compose.yml and .env (docs/setup.md, "On a home server"):
#
#   ./update.sh
#
# It gets the new image first and stops there if there is none. Otherwise
# it starts the new version, which migrates the database, and waits until
# it answers. With UPDATE_BACKUP=true in .env it first backs up the
# database with backup.sh from the folder; by default it does not, since
# that takes a while and a nightly backup usually exists anyway.
#
# The Update button of the web interface starts it too: install-updater.sh
# sets up a systemd unit that runs it when HomeMail leaves a request in
# update/. Then it also writes how far it got to update/status.json, which
# HomeMail shows.
set -euo pipefail
cd "$(dirname "$0")"

step=start

# status writes the state for HomeMail, if the updater is installed:
# status <state> [<version>] [<error>]. The texts are fixed ones, without
# quotes, so the JSON needs no escaping.
status() {
  [ -f update/status.json ] || return 0
  printf '{"state":"%s","step":"%s","version":"%s","error":"%s","at":"%s"}\n' \
    "$1" "$step" "${2:-}" "${3:-}" "$(date -u +%Y-%m-%dT%H:%M:%SZ)" >update/status.json.tmp
  mv update/status.json.tmp update/status.json
}

# The request from the Update button, if that is what started this: gone
# first, so that systemd does not start the script again with it.
if [ -f update/request ]; then
  echo "Asked for in HomeMail: $(cat update/request)"
  rm -f update/request
fi

trap 'status failed "" "the $step step failed: see journalctl -u homemail-update"' ERR

say() { printf '\n== %s\n' "$*"; }

# env_value prints a setting from .env, or nothing if it is not there:
# without quotes, and without a comment after it, as Compose reads it.
env_value() {
  grep -E "^$1=" .env | tail -n 1 | cut -d= -f2- | sed -E 's/[[:space:]]+#.*$//; s/[[:space:]]+$//' | tr -d "\"'" || true
}

pin=$(env_value HOMEMAIL_VERSION)
backup=$(env_value UPDATE_BACKUP)
host=$(env_value HOMEMAIL_BIND)
port=$(env_value HOMEMAIL_PORT)
image="$(env_value HOMEMAIL_IMAGE)"
image="${image:-ghcr.io/vedranw/homemail}:${pin:-latest}"
health="http://${host:-127.0.0.1}:${port:-8080}/api/health"

running=$(docker compose ps -q homemail)
old_image=""
if [ -n "$running" ]; then
  old_image=$(docker inspect -f '{{.Image}}' "$running")
  say "Now: $(docker compose exec -T homemail /homemail version)"
else
  say "HomeMail is not running."
fi
if [ -n "$pin" ]; then
  echo "HOMEMAIL_VERSION=$pin in .env: only releases of $pin are taken."
fi

step=pull
status running
say "Getting $image"
docker compose pull --quiet homemail
new_image=$(docker image inspect -f '{{.Id}}' "$image")
if [ "$new_image" = "$old_image" ]; then
  echo "Already the newest; nothing to do."
  status current
  exit 0
fi

if [ "$backup" = "true" ]; then
  step=backup
  status running
  if [ -x ./backup.sh ]; then
    say "Backing up the database first"
    ./backup.sh
  else
    say "UPDATE_BACKUP=true, but no backup.sh here: going on without a backup"
  fi
fi

step=restart
status running
say "Starting the new version"
docker compose up -d

printf 'Waiting for %s ' "$health"
for _ in $(seq 1 30); do
  if curl -fsS -o /dev/null "$health" 2>/dev/null; then
    echo "ok"
    now=$(docker compose exec -T homemail /homemail version)
    say "Now: $now"
    docker compose logs --since 5m homemail | grep -iE 'migrat|listening|error' | tail -n 10 || true
    # The old image is no longer used; it only takes disk space.
    if [ -n "$old_image" ]; then
      docker image rm "$old_image" >/dev/null 2>&1 || true
    fi
    status done "${now#homemail }"
    exit 0
  fi
  printf '.'
  sleep 2
done

echo " no answer after a minute."
say "Last lines of the log"
docker compose logs --tail 30 homemail
trap - ERR
status failed "" "the new version did not start: see docker compose logs homemail"
cat <<EOF

The new version did not start.
To go back: HOMEMAIL_VERSION=<the old version, e.g. 0.4.2> in .env, then
docker compose up -d (and restore the last backup if the database was
migrated).
EOF
exit 1
