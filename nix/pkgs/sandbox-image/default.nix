{
  stdenv,
  runCommand,
  jq,
  runner,
  firecracker,
  volumes,
  network,
  kernelVersion,
}:
# boot_args内のstoreパスはゲスト側
runCommand "sandbox-image"
  {
    nativeBuildInputs = [ jq ];
    __structuredAttrs = true;
    unsafeDiscardReferences.out = true;
    arch = stdenv.hostPlatform.parsed.cpu.name;
    volumes = map (v: {
      inherit (v)
        image
        size
        fsType
        label
        mkfsExtraArgs
        ;
    }) volumes;
    inherit network;
  }
  ''
    run=${runner}/bin/microvm-run
    config=$(grep -o -- '--config-file [^ ]*' "$run" | cut -d' ' -f2)
    if [ -z "$config" ]; then
      echo "failed to read firecracker config from $run" >&2
      exit 1
    fi
    runnerFirecracker=$(grep -o '/nix/store/[^ ]*/bin/firecracker' "$run" | head -n1)
    if ! "$runnerFirecracker" --version | grep -qxF "Firecracker v${firecracker.version}"; then
      echo "firecracker of the runner differs from ${firecracker.version}" >&2
      exit 1
    fi
    args='[]'
    if grep -q -- '--enable-pci' "$run"; then
      args='["--enable-pci"]'
    fi

    mkdir -p $out
    install -m 755 ${firecracker}/bin/firecracker ${firecracker}/bin/jailer $out/
    install -m 644 "$(jq -r '."boot-source".kernel_image_path' "$config")" $out/kernel
    install -m 644 "$(jq -r '."boot-source".initrd_path' "$config")" $out/initrd
    jq -r '.drives[] | select(.path_on_host | startswith("/nix/store/")) | "\(.drive_id) \(.path_on_host)"' "$config" |
      while read -r id path; do
        install -m 644 "$path" "$out/$id"
      done
    jq '."boot-source".kernel_image_path = "kernel"
      | ."boot-source".initrd_path = "initrd"
      | .drives |= map(if .path_on_host | startswith("/nix/store/") then .path_on_host = .drive_id else . end)' \
      "$config" > config.json

    files=$(cd $out && for f in *; do
      jq -n --arg name "$f" --arg digest "sha256:$(sha256sum "$f" | cut -d' ' -f1)" '{($name): $digest}'
    done | jq -s add)
    jq -n \
      --arg arch "$(jq -r .arch "$NIX_ATTRS_JSON_FILE")" \
      --arg kernelVersion ${kernelVersion} \
      --argjson args "$args" \
      --slurpfile config config.json \
      --argjson volumes "$(jq .volumes "$NIX_ATTRS_JSON_FILE")" \
      --argjson network "$(jq .network "$NIX_ATTRS_JSON_FILE")" \
      --argjson files "$files" \
      '{arch: $arch, firecracker: "firecracker", jailer: "jailer", args: $args, kernelVersion: $kernelVersion,
        config: $config[0], volumes: $volumes, network: $network, files: $files}' \
      > $out/image.json
  ''
