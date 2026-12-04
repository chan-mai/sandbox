#!/usr/bin/env bash
set -euo pipefail

vm_dir=${1:-/var/lib/sandbox/vms/dev}
name=${2:-snap}
snap_dir=$vm_dir/snapshots/$name

api() {
  curl -fsS --unix-socket "$vm_dir/api.sock" -X "$1" "http://localhost$2" \
    -H 'Content-Type: application/json' -d "$3"
}

mkdir -p "$snap_dir"
# reflinkはNOCOW属性の一致が条件
if lsattr "$vm_dir"/*.img | awk '{print $1}' | grep -q C; then
  chattr +C "$snap_dir"
fi

start=$(date +%s%N)
api PATCH /vm '{"state": "Paused"}'
api PUT /snapshot/create "$(jq -cn --arg s "$snap_dir/vmstate" --arg m "$snap_dir/mem" \
  '{snapshot_type: "Full", snapshot_path: $s, mem_file_path: $m}')"
for img in "$vm_dir"/*.img; do
  cp --reflink=always "$img" "$snap_dir/"
done
end=$(date +%s%N)

echo "snapshot created: $snap_dir ($(( (end - start) / 1000000 )) ms)"
du -sh --apparent-size "$snap_dir"/*
