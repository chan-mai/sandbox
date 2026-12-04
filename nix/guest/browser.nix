{ config, pkgs, ... }:
let
  cdpPort = 9222;
  user = config.users.users.browser;
  runtimeDir = "/run/user/${toString user.uid}";
  pulseSocket = "/run/pulse-sandbox/native";

  chromium = pkgs.chromium.override {
    commandLineArgs = builtins.concatStringsSep " " [
      "--ozone-platform=x11"
      "--ignore-gpu-blocklist"
      "--use-gl=angle"
      "--use-angle=gl"
      "--no-first-run"
      "--no-default-browser-check"
      "--password-store=basic"
      "--remote-debugging-address=127.0.0.1"
      "--remote-debugging-port=${toString cdpPort}"
      "--user-data-dir=${user.home}/.local/share/sandbox-chromium"
    ];
  };

  # root実行時のsandbox無効化回避
  launcher = pkgs.writeShellScriptBin "chromium" ''
    if [ "$(${pkgs.coreutils}/bin/id -u)" != ${toString user.uid} ]; then
      exec ${pkgs.util-linux}/bin/runuser -u ${user.name} -- ${pkgs.coreutils}/bin/env -i \
        HOME=${user.home} \
        USER=${user.name} \
        PATH=/run/current-system/sw/bin \
        LANG="''${LANG:-C.UTF-8}" \
        DISPLAY="''${DISPLAY:-:0}" \
        GTK_IM_MODULE=fcitx \
        GTK_IM_MODULE_FILE=/run/current-system/sw/etc/gtk-3.0/immodules.cache \
        XMODIFIERS=@im=fcitx \
        XDG_RUNTIME_DIR=${runtimeDir} \
        DBUS_SESSION_BUS_ADDRESS=unix:path=${runtimeDir}/bus \
        PULSE_SERVER=unix:${pulseSocket} \
        ${chromium}/bin/chromium "$@"
    fi
    exec ${chromium}/bin/chromium "$@"
  '';

  browserPackage = pkgs.symlinkJoin {
    name = "sandbox-browser";
    paths = [
      launcher
      chromium
    ];
  };
in
{
  users.users.browser = {
    isNormalUser = true;
    uid = 1000;
    linger = true;
  };

  environment.systemPackages = [ browserPackage ];

  # /run/user/0はbrowserユーザから参照不可
  services.pulseaudio.extraConfig = ''
    load-module module-native-protocol-unix socket=${pulseSocket} auth-anonymous=1
  '';
  systemd.tmpfiles.rules = [ "d /run/pulse-sandbox 0755 ${config.sandbox.desktopUser} root -" ];

  systemd.user.services.chromium = {
    description = "Chromium with CDP";
    wantedBy = [ "default.target" ];
    # CDP応答時点でIME利用可, 起動完了判定と一致
    wants = [ "fcitx5.service" ];
    after = [ "fcitx5.service" ];
    unitConfig.ConditionUser = user.name;
    environment = {
      DISPLAY = ":0";
      GTK_IM_MODULE = "fcitx";
      # GTK既定はgtk自身のストアパス内のみ参照
      GTK_IM_MODULE_FILE = "/run/current-system/sw/etc/gtk-3.0/immodules.cache";
      XMODIFIERS = "@im=fcitx";
      PULSE_SERVER = "unix:${pulseSocket}";
    };
    serviceConfig = {
      ExecStartPre = "${pkgs.bash}/bin/bash -c 'until [ -S /tmp/.X11-unix/X0 ]; do sleep 0.5; done'";
      ExecStart = "${chromium}/bin/chromium";
      Restart = "always";
    };
  };

  systemd.services.cdp-vsock = {
    description = "CDP over vsock";
    wantedBy = [ "multi-user.target" ];
    serviceConfig = {
      ExecStart = "${pkgs.socat}/bin/socat VSOCK-LISTEN:${toString cdpPort},fork,reuseaddr TCP:127.0.0.1:${toString cdpPort}";
      Restart = "always";
      DynamicUser = true;
    };
  };
}
