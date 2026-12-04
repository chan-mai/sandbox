#!/usr/bin/env bash
set -euo pipefail

firecracker=${1:?usage: restore.sh FIRECRACKER_BIN [VM_DIR] [SNAPSHOT_NAME]}
vm_dir=${2:-/var/lib/sandbox/vms/dev}
name=${3:-snap}
snap_dir=$vm_dir/snapshots/$name

cd "$vm_dir"
rm -f api.sock notify.vsock notify.vsock_*

# メモリ状態とディスク内容の一致維持
for img in "$snap_dir"/*.img; do
  cp --reflink=always "$img" "$vm_dir/"
done

"$firecracker" --api-sock api.sock --enable-pci &
fc_pid=$!
trap 'kill $fc_pid 2>/dev/null || true' INT TERM

while [ ! -S api.sock ]; do sleep 0.01; done

start=$(date +%s%N)
curl -fsS --unix-socket api.sock -X PUT http://localhost/snapshot/load \
  -H 'Content-Type: application/json' \
  -d "$(jq -cn --arg s "$snap_dir/vmstate" --arg m "$snap_dir/mem" \
    '{snapshot_path: $s, mem_backend: {backend_type: "File", backend_path: $m}, resume_vm: true}')"
end=$(date +%s%N)
echo "snapshot loaded and resumed ($(( (end - start) / 1000000 )) ms)" >&2

wait "$fc_pid"
