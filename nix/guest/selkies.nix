{ config, pkgs, ... }:
let
  selkies = pkgs.callPackage ../pkgs/selkies { };
  port = 8080;
in
{
  services.pulseaudio = {
    enable = true;
    # Selkiesの既定取得元output.monitor
    extraConfig = ''
      load-module module-null-sink sink_name=output
      set-default-sink output
    '';
  };

  # 同梱ユニットのConditionUser=!root解除
  systemd.user.services.pulseaudio.unitConfig.ConditionUser = [
    ""
    config.sandbox.desktopUser
  ];
  systemd.user.sockets.pulseaudio.unitConfig.ConditionUser = [
    ""
    config.sandbox.desktopUser
  ];

  systemd.user.services.selkies = {
    description = "Selkies remote desktop streaming";
    wantedBy = [ "default.target" ];
    requires = [ "xvfb.service" ];
    after = [
      "xvfb.service"
      "pulseaudio.service"
    ];
    wants = [ "pulseaudio.service" ];
    unitConfig.ConditionUser = config.sandbox.desktopUser;
    environment.DISPLAY = ":0";
    serviceConfig = {
      # 認証はvsockの先のorchestrator担当
      ExecStart = builtins.concatStringsSep " " [
        "${selkies}/bin/selkies"
        "--addr=127.0.0.1"
        "--port=${toString port}"
        "--enable-basic-auth=false"
      ];
      Restart = "always";
    };
  };

  systemd.services.selkies-vsock = {
    description = "Selkies over vsock";
    wantedBy = [ "multi-user.target" ];
    serviceConfig = {
      ExecStart = "${pkgs.socat}/bin/socat VSOCK-LISTEN:${toString port},fork,reuseaddr TCP:127.0.0.1:${toString port}";
      Restart = "always";
      DynamicUser = true;
    };
  };
}
