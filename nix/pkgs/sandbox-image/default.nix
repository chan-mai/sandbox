{
  runCommand,
  jq,
  runner,
  volumes,
  network,
  kernelVersion,
}:
# orchestrator用イメージ定義
runCommand "sandbox-image"
  {
    nativeBuildInputs = [ jq ];
    exportReferencesGraph = [
      "graph"
      runner
    ];
    volumes = builtins.toJSON (
      map (v: {
        inherit (v)
          image
          size
          fsType
          label
          mkfsExtraArgs
          ;
      }) volumes
    );
    network = builtins.toJSON network;
    passAsFile = [
      "volumes"
      "network"
    ];
  }
  ''
    run=${runner}/bin/microvm-run
    config=$(grep -o -- '--config-file [^ ]*' "$run" | cut -d' ' -f2)
    firecracker=$(grep -o '/nix/store/[^ ]*/bin/firecracker' "$run" | head -n1)
    if [ -z "$config" ] || [ -z "$firecracker" ]; then
      echo "failed to read firecracker invocation from $run" >&2
      exit 1
    fi
    args='[]'
    if grep -q -- '--enable-pci' "$run"; then
      args='["--enable-pci"]'
    fi
    # Jailer chroot内へのbind mount対象
    roots=$( (echo "$firecracker"; jq -r '(."boot-source" | .kernel_image_path, .initrd_path), .drives[].path_on_host' "$config") \
      | grep '^/nix/store/' | cut -d/ -f1-4 | sort -u)
    jailPaths=$(awk -v roots="$roots" '
      BEGIN { n = split(roots, r, "\n"); for (i = 1; i <= n; i++) queue[++qt] = r[i] }
      { path = $0; getline; getline cnt; for (i = 1; i <= cnt; i++) { getline ref; refs[path] = refs[path] " " ref } }
      END {
        while (qh < qt) {
          p = queue[++qh]
          if (p in seen) continue
          seen[p] = 1; print p
          m = split(refs[p], rs, " ")
          for (i = 1; i <= m; i++) if (!(rs[i] in seen)) queue[++qt] = rs[i]
        }
      }' graph | sort | jq -R . | jq -s .)
    for r in $roots; do
      if ! echo "$jailPaths" | jq -e --arg r "$r" 'index($r)' >/dev/null; then
        echo "jail path $r is missing from the runner closure" >&2
        exit 1
      fi
    done
    mkdir -p $out
    jq -n \
      --arg firecracker "$firecracker" \
      --arg kernelVersion ${kernelVersion} \
      --argjson args "$args" \
      --argjson jailPaths "$jailPaths" \
      --slurpfile config "$config" \
      --slurpfile volumes "$volumesPath" \
      --slurpfile network "$networkPath" \
      '{firecracker: $firecracker, args: $args, kernelVersion: $kernelVersion, jailPaths: $jailPaths, config: $config[0], volumes: $volumes[0], network: $network[0]}' \
      > $out/image.json
  ''
