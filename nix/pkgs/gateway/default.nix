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

  vendorHash = "sha256-9/wut8nmHfRSwoTUxf1YgdFqggGe+eh9YCzLLpFFaUU=";

  env.CGO_ENABLED = 0;

  meta = {
    description = "Gateway that serves the sandbox API across multiple orchestrator nodes";
    mainProgram = "gateway";
    platforms = lib.platforms.unix;
  };
}
