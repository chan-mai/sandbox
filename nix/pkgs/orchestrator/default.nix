{
  lib,
  buildGoModule,
  makeWrapper,
  btrfs-progs,
  e2fsprogs,
  iproute2,
  nftables,
  procps,
  image ? null,
}:
buildGoModule {
  pname = "sandbox-orchestrator";
  version = "0.1.0";

  src = lib.fileset.toSource {
    root = ../../../orchestrator;
    fileset = ../../../orchestrator;
  };

  vendorHash = "sha256-2hJ6rsHYvZ3prMqDz/gW15PCORubocb4aVSD6pwFqpg=";

  env.CGO_ENABLED = 0;

  nativeBuildInputs = [ makeWrapper ];

  postInstall = ''
    wrapProgram $out/bin/orchestrator \
      --prefix PATH : ${
        lib.makeBinPath [
          btrfs-progs
          e2fsprogs
          iproute2
          nftables
          procps
        ]
      } \
      --add-flags -self-update=false ${lib.optionalString (image != null) "--add-flags -image=${image}"}
  '';

  meta = {
    description = "Firecracker sandbox VM orchestrator";
    mainProgram = "orchestrator";
    platforms = lib.platforms.linux;
  };
}
