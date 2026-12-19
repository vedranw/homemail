#!/bin/bash
# Sets up the Update button of HomeMail's web interface on this machine,
# once. Run it in the folder of docker-compose.yml, next to update.sh:
#
#   sudo ./install-updater.sh
#
# It makes the folder update/ that HomeMail's container shares with this
# machine, and a systemd unit that runs update.sh as you when HomeMail
# leaves a request there. The container gets no power over Docker: all it
# can do is ask for the newest release. To take it away again:
#
#   sudo systemctl disable --now homemail-update.path
#   sudo rm /etc/systemd/system/homemail-update.{path,service}
set -euo pipefail

if [ "$(id -u)" != 0 ]; then
  echo "Run it with sudo: sudo $0" >&2
  exit 1
fi
user=${SUDO_USER:-}
if [ -z "$user" ] || [ "$user" = root ]; then
  echo "Run it with sudo from the account that runs HomeMail, not as root." >&2
  exit 1
fi
dir=$(cd "$(dirname "$0")" && pwd)
for f in docker-compose.yml .env update.sh; do
  if [ ! -e "$dir/$f" ]; then
    echo "No $f in $dir: run this in the folder of HomeMail's docker-compose.yml." >&2
    exit 1
  fi
done
chmod +x "$dir/update.sh"
if ! id -nG "$user" | grep -qw docker; then
  echo "$user is not in the group docker, which update.sh needs: sudo usermod -aG docker $user" >&2
  exit 1
fi

# The shared folder: yours, and writable by the group of the container's
# user (65532, "nonroot" in the image), so that HomeMail can leave its
# request. New files in it keep that group (the setgid bit, the 2).
mkdir -p "$dir/update"
chown "$user":65532 "$dir/update"
chmod 2770 "$dir/update"
if [ ! -f "$dir/update/status.json" ]; then
  printf '{"state":"ready","at":"%s"}\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" >"$dir/update/status.json"
  chown "$user":65532 "$dir/update/status.json"
  chmod 644 "$dir/update/status.json"
fi

cat >/etc/systemd/system/homemail-update.service <<EOF
[Unit]
Description=Update HomeMail to the newest release
After=docker.service

[Service]
Type=oneshot
User=$user
WorkingDirectory=$dir
ExecStart=$dir/update.sh
TimeoutStartSec=30min
EOF

cat >/etc/systemd/system/homemail-update.path <<EOF
[Unit]
Description=Wait for the Update button of HomeMail

[Path]
PathExists=$dir/update/request

[Install]
WantedBy=multi-user.target
EOF

systemctl daemon-reload
systemctl enable --now homemail-update.path

cat <<EOF

The updater is installed. HomeMail sees it once its container shares
update/, as the docker-compose.yml of version 0.6 and later does: if yours
is older, get the new one, then start HomeMail again:

  curl -fsSLO https://raw.githubusercontent.com/vedranw/homemail/main/docker-compose.yml
  docker compose up -d

What an update did: journalctl -u homemail-update
EOF
