#!/usr/bin/env bash
set -euo pipefail

tap=sbx-tap0
host_addr=172.16.0.1/30
guest_net=172.16.0.0/30
uplink=$(ip -j route show default | jq -r '.[0].dev')

if ! ip link show "$tap" >/dev/null 2>&1; then
  ip tuntap add dev "$tap" mode tap
  ip addr add "$host_addr" dev "$tap"
fi
ip link set "$tap" up

sysctl -qw net.ipv4.ip_forward=1

nft -f - <<EOF
table ip sandbox
delete table ip sandbox
table ip sandbox {
  chain postrouting {
    type nat hook postrouting priority srcnat; policy accept;
    ip saddr $guest_net oifname "$uplink" masquerade
  }
  chain forward {
    type filter hook forward priority filter; policy accept;
    iifname "$tap" oifname "$uplink" accept
    iifname "$uplink" oifname "$tap" ct state established,related accept
    iifname "$uplink" oifname "$tap" drop
  }
}
EOF
