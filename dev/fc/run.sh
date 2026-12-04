#!/usr/bin/env bash
set -euo pipefail

runner=${1:?usage: run.sh RUNNER_PATH [VM_DIR]}
vm_dir=${2:-/var/lib/sandbox/vms/dev}

if [ ! -d "$vm_dir" ]; then
  mkdir -p "$(dirname "$vm_dir")"
  btrfs subvolume create "$vm_dir"
fi

cd "$vm_dir"
exec "$runner/bin/microvm-run"
