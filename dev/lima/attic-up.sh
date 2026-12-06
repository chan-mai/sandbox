#!/usr/bin/env bash
set -euo pipefail

repo=$(cd "$(dirname "$0")/../.." && pwd)
# 追加ディスク上, Lima VM再作成後のキャッシュ保持
state=/var/lib/sandbox/attic
listen=127.0.0.1:8090
endpoint=http://$listen/
cache=sandbox

if [ "$(id -u)" -ne 0 ]; then
  echo "run as root" >&2
  exit 1
fi
# sudoのsecure_pathにnix不在
export PATH=/nix/var/nix/profiles/default/bin:$PATH

server=$(nix build --inputs-from "path:$repo" --no-link --print-out-paths nixpkgs#attic-server)
client=$(nix build --inputs-from "path:$repo" --no-link --print-out-paths nixpkgs#attic-client)
ln -sfn "$server" /nix/var/nix/gcroots/sandbox-attic-server
ln -sfn "$client" /nix/var/nix/gcroots/sandbox-attic-client

install -d -m 700 "$state" "$state/storage"
if [ ! -f "$state/env" ]; then
  (umask 077 && echo "ATTIC_SERVER_TOKEN_HS256_SECRET_BASE64=$(head -c 64 /dev/urandom | base64 -w0)" >"$state/env")
fi

cat >"$state/server.toml" <<EOF
listen = "$listen"
api-endpoint = "$endpoint"

[database]
url = "sqlite://$state/server.db?mode=rwc"

[storage]
type = "local"
path = "$state/storage"

[chunking]
nar-size-threshold = 65536
min-size = 16384
avg-size = 65536
max-size = 262144

[compression]
type = "zstd"

[garbage-collection]
interval = "12 hours"
EOF

cat >/etc/systemd/system/atticd.service <<EOF
[Unit]
Description=Attic binary cache server
After=network.target
RequiresMountsFor=$state

[Service]
EnvironmentFile=$state/env
ExecStart=$server/bin/atticd -f $state/server.toml --mode monolithic
Restart=on-failure

[Install]
WantedBy=multi-user.target
EOF
systemctl daemon-reload
systemctl enable --now atticd.service
systemctl restart atticd.service
for _ in $(seq 1 50); do
  curl -fsS -o /dev/null "$endpoint" 2>/dev/null && break
  sleep 0.2
done

if [ ! -f "$state/token" ]; then
  # shellcheck disable=SC1091
  token=$(set -a && . "$state/env" && "$server/bin/atticadm" -f "$state/server.toml" make-token \
    --sub sandbox-host --validity "10y" \
    --pull "$cache" --push "$cache" --create-cache "$cache" --configure-cache "$cache")
  (umask 077 && echo "$token" >"$state/token")
fi

export HOME=/root
"$client/bin/attic" login local "$endpoint" "$(cat "$state/token")"
if ! "$client/bin/attic" cache info "local:$cache" >/dev/null 2>&1; then
  "$client/bin/attic" cache create --public "local:$cache"
fi
# cache infoの出力先は標準エラー
pubkey=$("$client/bin/attic" cache info "local:$cache" 2>&1 | sed -n 's/^ *Public Key: //p')
if [ -z "$pubkey" ]; then
  echo "failed to read public key of cache $cache" >&2
  exit 1
fi

# nix.confはプロビジョニングで毎回再生成
cat >/etc/nix/attic.conf <<EOF
extra-substituters = ${endpoint}${cache}
extra-trusted-public-keys = $pubkey
EOF
grep -qxF '!include /etc/nix/attic.conf' /etc/nix/nix.conf || echo '!include /etc/nix/attic.conf' >>/etc/nix/nix.conf
systemctl restart nix-daemon

cat >/etc/systemd/system/attic-watch-store.service <<EOF
[Unit]
Description=Push new Nix store paths to Attic
Requires=atticd.service
After=atticd.service

[Service]
Environment=HOME=/root
ExecStart=$client/bin/attic watch-store local:$cache
Restart=always
RestartSec=5

[Install]
WantedBy=multi-user.target
EOF
systemctl daemon-reload
systemctl enable --now attic-watch-store.service
systemctl restart attic-watch-store.service

# watch-storeは起動後の新規パスのみ対象
for pkg in image orchestrator gateway; do
  "$client/bin/attic" push "local:$cache" "$(nix build --no-link --print-out-paths "path:$repo#$pkg")"
done

echo "attic cache ${endpoint}${cache} ($pubkey)"
