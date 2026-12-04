{ lib, buildGoModule }:
buildGoModule {
  pname = "sandbox-agent";
  version = "0.1.0";

  src = lib.fileset.toSource {
    root = ../../../agent;
    fileset = ../../../agent;
  };

  vendorHash = "sha256-LjM5B6PRL6rNAJ43+RBzKmRsPTNgE+TMeLkUfOVidqs=";

  env.CGO_ENABLED = 0;

  postInstall = ''
    mv $out/bin/agent $out/bin/sandbox-agent
  '';

  meta = {
    description = "Guest agent serving exec, pty and file APIs";
    mainProgram = "sandbox-agent";
    platforms = lib.platforms.linux;
  };
}
