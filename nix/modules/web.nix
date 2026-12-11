{
  config,
  lib,
  pkgs,
  ...
}:
let
  cfg = config.services.sandbox-web;
in
{
  options.services.sandbox-web = {
    enable = lib.mkEnableOption "the sandbox web UI";
    package = lib.mkOption {
      type = lib.types.path;
      example = lib.literalExpression ''
        pkgs.fetchzip {
          url = "https://github.com/chan-mai/sandbox/releases/download/v<version>/web-<version>.tar.gz";
          hash = "...";
          stripRoot = false;
        }
      '';
      description = "Extracted web release archive containing server/index.mjs.";
    };
    nodejs = lib.mkOption {
      type = lib.types.package;
      default = pkgs.nodejs_26;
      defaultText = lib.literalExpression "pkgs.nodejs_26";
      description = "Node.js used to run the web UI.";
    };
    host = lib.mkOption {
      type = lib.types.str;
      default = "127.0.0.1";
      description = "Listen address.";
    };
    port = lib.mkOption {
      type = lib.types.port;
      default = 3000;
      description = "Listen port.";
    };
    apiUrl = lib.mkOption {
      type = lib.types.str;
      default = "http://127.0.0.1:7070";
      description = "URL of the gateway HTTP API.";
    };
  };

  config = lib.mkIf cfg.enable {
    systemd.services.sandbox-web = {
      description = "Sandbox web UI";
      wantedBy = [ "multi-user.target" ];
      wants = [ "network-online.target" ];
      after = [
        "network-online.target"
        "sandbox-gateway.service"
      ];
      environment = {
        HOST = cfg.host;
        PORT = toString cfg.port;
        NUXT_SANDBOX_API_URL = cfg.apiUrl;
      };
      serviceConfig = {
        ExecStart = "${lib.getExe cfg.nodejs} ${cfg.package}/server/index.mjs";
        Restart = "on-failure";
        DynamicUser = true;
        NoNewPrivileges = true;
        ProtectSystem = "strict";
        ProtectHome = true;
        PrivateTmp = true;
        PrivateDevices = true;
        RestrictAddressFamilies = [
          "AF_UNIX"
          "AF_INET"
          "AF_INET6"
        ];
      };
    };
  };
}
