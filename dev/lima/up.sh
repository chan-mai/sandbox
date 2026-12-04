#!/usr/bin/env bash
set -euo pipefail

name=sandbox-host
data_disk=sandbox-host-data
data_size=${SANDBOX_DATA_SIZE:-100GiB}
repo=$(cd "$(dirname "$0")/../.." && pwd)

if ! limactl disk list --json | jq -e --arg n "$data_disk" 'select(.name == $n)' >/dev/null; then
  limactl disk create "$data_disk" --size "$data_size" --format raw
fi

if limactl list --json | jq -e --arg n "$name" 'select(.name == $n)' >/dev/null; then
  limactl start "$name"
else
  limactl start --tty=false --name="$name" \
    --set ".mounts = [{\"location\": \"$repo\", \"writable\": false}]" \
    "$repo/dev/lima/sandbox-host.yaml"
fi
