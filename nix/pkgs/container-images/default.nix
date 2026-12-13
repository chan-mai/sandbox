{
  lib,
  dockerTools,
  runCommand,
  nodejs-slim_26,
  version,
  gatewayBinary,
  webDir,
}:
let
  uid = "65532";
  labels = {
    "org.opencontainers.image.source" = "https://github.com/chan-mai/sandbox";
    "org.opencontainers.image.version" = version;
  };
  gateway = runCommand "sandbox-gateway-${version}" { } ''
    install -Dm755 ${gatewayBinary} $out/bin/gateway
  '';
  web = runCommand "sandbox-web-${version}" { } ''
    cp -r ${webDir} $out
  '';
in
{
  gateway = dockerTools.streamLayeredImage {
    name = "sandbox-gateway";
    tag = version;
    contents = [ gateway ];
    fakeRootCommands = ''
      mkdir -p var/lib/sandbox-gateway run/sandbox-gateway
      chown ${uid}:${uid} var/lib/sandbox-gateway run/sandbox-gateway
      chmod 0700 var/lib/sandbox-gateway run/sandbox-gateway
    '';
    config = {
      Entrypoint = [ "/bin/gateway" ];
      Cmd = [
        "-listen"
        ":7070"
      ];
      User = "${uid}:${uid}";
      ExposedPorts = {
        "7070/tcp" = { };
        "7443/tcp" = { };
      };
      Volumes."/var/lib/sandbox-gateway" = { };
      Labels = labels;
    };
  };

  web = dockerTools.streamLayeredImage {
    name = "sandbox-web";
    tag = version;
    fakeRootCommands = ''
      mkdir -p tmp
      chmod 1777 tmp
    '';
    config = {
      Entrypoint = [
        (lib.getExe nodejs-slim_26)
        "${web}/server/index.mjs"
      ];
      Env = [
        "HOST=0.0.0.0"
        "PORT=3000"
        "NUXT_SANDBOX_API_URL=http://127.0.0.1:7070"
      ];
      User = "${uid}:${uid}";
      ExposedPorts."3000/tcp" = { };
      Labels = labels;
    };
  };
}
