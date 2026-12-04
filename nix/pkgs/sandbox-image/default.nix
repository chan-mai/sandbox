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
    mkdir -p $out
    jq -n \
      --arg firecracker "$firecracker" \
      --arg kernelVersion ${kernelVersion} \
      --argjson args "$args" \
      --slurpfile config "$config" \
      --slurpfile volumes "$volumesPath" \
      --slurpfile network "$networkPath" \
      '{firecracker: $firecracker, args: $args, kernelVersion: $kernelVersion, config: $config[0], volumes: $volumes[0], network: $network[0]}' \
      > $out/image.json
  ''
