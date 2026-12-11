{
  config,
  lib,
  ...
}:
let
  cfg = config.services.sandbox-orchestrator;
in
{
  options.services.sandbox-orchestrator = {
    enable = lib.mkEnableOption "the sandbox orchestrator";
    package = lib.mkOption {
      type = lib.types.package;
      description = "Package providing the orchestrator binary, the flake package already sets -image.";
    };
    stateDir = lib.mkOption {
      type = lib.types.str;
      default = "/var/lib/sandbox";
      description = "Directory for VMs and snapshots, must be on btrfs.";
    };
    extraArgs = lib.mkOption {
      type = lib.types.listOf lib.types.str;
      default = [ ];
      example = [
        "-shapes"
        "2x2048,4x8192"
      ];
      description = "Additional command line options.";
    };
  };

  config = lib.mkIf cfg.enable {
    environment.systemPackages = [ cfg.package ];
    # egress監査ログ
    boot.kernelModules = [ "nfnetlink_log" ];
    systemd.services.sandbox-orchestrator = {
      description = "Sandbox orchestrator";
      wantedBy = [ "multi-user.target" ];
      wants = [ "network-online.target" ];
      after = [ "network-online.target" ];
      # orchestrator joinの実行前
      unitConfig.ConditionPathExists = "${cfg.stateDir}/node";
      serviceConfig = {
        ExecStart = lib.escapeShellArgs (
          [
            (lib.getExe cfg.package)
            "-state-dir"
            cfg.stateDir
          ]
          ++ cfg.extraArgs
        );
        Restart = "on-failure";
        # 停止, 再起動時にVM, egressプロキシ, uffd handlerを維持
        KillMode = "process";
        LimitNOFILE = 1048576;
      };
    };
  };
}
