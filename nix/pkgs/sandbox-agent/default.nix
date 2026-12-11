{ lib, buildGoModule }:
buildGoModule {
  pname = "sandbox-agent";
  version = "0.1.0";

  src = lib.fileset.toSource {
    root = ../../../agent;
    fileset = ../../../agent;
  };

  vendorHash = "sha256-656jkoRCREjTVxF979DY1nLbax/VmSijClt7dlRhN5Q=";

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
