{
  lib,
  buildGoModule,
}:
buildGoModule {
  pname = "sandbox-gateway";
  version = "0.1.0";

  src = lib.fileset.toSource {
    root = ../../../gateway;
    fileset = ../../../gateway;
  };

  vendorHash = "sha256-U8ZGedQlAEaDAN/botiz/5wzTsSR4rCPxe+zZZ9gp6I=";

  env.CGO_ENABLED = 0;

  meta = {
    description = "Gateway that serves the sandbox API across multiple orchestrator nodes";
    mainProgram = "gateway";
    platforms = lib.platforms.unix;
  };
}
