#!/bin/sh
# Baut und installiert/aktualisiert den Dolmetscher auf dem KI-Server (Server-Dienst + Client-Downloads).
# Aufruf im Projektverzeichnis: deploy/install.sh [root@host]
# Ziel und Server-Vorgabe der Clients aus deploy/local.env (Vorlage: deploy/local.env.example).
set -e
cd "$(dirname "$0")/.."
[ -f deploy/local.env ] && . ./deploy/local.env
H=${1:-$DOLMETSCHER_HOST}
[ -n "$H" ] || { echo "Ziel fehlt: deploy/install.sh root@host oder DOLMETSCHER_HOST in deploy/local.env" >&2; exit 1; }
# Version kommt aus dem Git-Tag (build.sh). Ausgerollt wird nur ein sauberer Stand.
[ -z "$(git status --porcelain)" ] || [ -n "$ALLOW_DIRTY" ] || { echo "Arbeitsverzeichnis nicht sauber (ALLOW_DIRTY=1 zum Erzwingen)" >&2; exit 1; }
./build.sh >/dev/null
echo "Version $(git describe --tags --always --dirty)"
scp -q build/dolmetscher-server "$H:/usr/local/bin/dolmetscher-server.neu"
scp -q deploy/dolmetscher.service "$H:/etc/systemd/system/dolmetscher.service"
ssh "$H" 'mkdir -p /var/lib/dolmetscher/downloads.neu'
scp -q build/dolmetscher-client-* $(ls build/dolmetscher-fenster-* 2>/dev/null) build/SHA256SUMS "$H:/var/lib/dolmetscher/downloads.neu/"
ssh "$H" 'set -e
id dolmetscher >/dev/null 2>&1 || useradd --system --home-dir /var/lib/dolmetscher --shell /usr/sbin/nologin dolmetscher
[ -f /etc/default/dolmetscher ] || echo "DOLMETSCHER_OPTS=\"-listen :8090\"" > /etc/default/dolmetscher
rm -rf /var/lib/dolmetscher/downloads; mv /var/lib/dolmetscher/downloads.neu /var/lib/dolmetscher/downloads
chmod 755 /var/lib/dolmetscher/downloads; chmod 644 /var/lib/dolmetscher/downloads/*; chmod 755 /var/lib/dolmetscher/downloads/*linux*
mv /usr/local/bin/dolmetscher-server.neu /usr/local/bin/dolmetscher-server
systemctl daemon-reload; systemctl enable dolmetscher >/dev/null 2>&1; systemctl restart dolmetscher
sleep 1; systemctl is-active dolmetscher; curl -s localhost:8090/health'
