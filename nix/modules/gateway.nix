{
  config,
  lib,
  ...
}:
let
  cfg = config.services.sandbox-gateway;
in
{
  options.services.sandbox-gateway = {
    enable = lib.mkEnableOption "the sandbox gateway";
    package = lib.mkOption {
      type = lib.types.package;
      description = "Package providing the gateway binary.";
    };
    webauthnOrigin = lib.mkOption {
      type = lib.types.str;
      example = "https://sandbox.example.com";
      description = "Origin of the web UI, passed as SANDBOX_WEBAUTHN_ORIGIN.";
    };
    listen = lib.mkOption {
      type = lib.types.str;
      default = "127.0.0.1:7070";
      description = "HTTP API listen address.";
    };
    tunnelPort = lib.mkOption {
      type = lib.types.port;
      default = 7443;
      description = "Port orchestrators connect to.";
    };
    metricsListen = lib.mkOption {
      type = lib.types.nullOr lib.types.str;
      default = null;
      example = "127.0.0.1:9470";
      description = "Listen address for Prometheus metrics, null disables.";
    };
    publicUrl = lib.mkOption {
      type = lib.types.nullOr lib.types.str;
      default = null;
      example = "https://sandbox.example.com";
      description = "Origin used in desktop and port preview URLs, null uses the scheme and host of each request.";
    };
    openFirewall = lib.mkOption {
      type = lib.types.bool;
      default = false;
      description = "Open tunnelPort in the firewall.";
    };
    extraArgs = lib.mkOption {
      type = lib.types.listOf lib.types.str;
      default = [ ];
      example = [
        "-tunnel-advertise"
        "gateway.example.com:7443"
      ];
      description = "Additional command line options.";
    };
  };

  config = lib.mkIf cfg.enable {
    environment.systemPackages = [ cfg.package ];
    networking.firewall.allowedTCPPorts = lib.mkIf cfg.openFirewall [ cfg.tunnelPort ];
    systemd.services.sandbox-gateway = {
      description = "Sandbox gateway";
      wantedBy = [ "multi-user.target" ];
      wants = [ "network-online.target" ];
      after = [ "network-online.target" ];
      environment.SANDBOX_WEBAUTHN_ORIGIN = cfg.webauthnOrigin;
      serviceConfig = {
        ExecStart = lib.escapeShellArgs (
          [
            (lib.getExe cfg.package)
            "-state-dir"
            "/var/lib/sandbox-gateway"
            "-listen"
            cfg.listen
            "-tunnel-listen"
            ":${toString cfg.tunnelPort}"
          ]
          ++ lib.optionals (cfg.metricsListen != null) [
            "-metrics-listen"
            cfg.metricsListen
          ]
          ++ lib.optionals (cfg.publicUrl != null) [
            "-public-url"
            cfg.publicUrl
          ]
          ++ cfg.extraArgs
        );
        Restart = "on-failure";
        DynamicUser = true;
        StateDirectory = "sandbox-gateway";
        StateDirectoryMode = "0700";
        RuntimeDirectory = "sandbox-gateway";
        RuntimeDirectoryMode = "0700";
        NoNewPrivileges = true;
        ProtectSystem = "strict";
        ProtectHome = true;
        PrivateTmp = true;
        PrivateDevices = true;
        ProtectKernelTunables = true;
        ProtectKernelModules = true;
        ProtectControlGroups = true;
        RestrictAddressFamilies = [
          "AF_UNIX"
          "AF_INET"
          "AF_INET6"
        ];
      };
    };
  };
}
