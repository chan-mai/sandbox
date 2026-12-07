{ lib, ... }:
{
  imports = [
    ./microvm.nix
    ./network.nix
    ./desktop.nix
    ./browser.nix
    ./selkies.nix
    ./packages.nix
    ./fhs.nix
    ./clock.nix
    ./agent.nix
    ./egress.nix
  ];

  options.sandbox.desktopUser = lib.mkOption {
    type = lib.types.str;
    default = "root";
    description = "User that runs the desktop session, browser and streaming server.";
  };

  config = {
    networking.hostName = "sandbox";
    system.stateVersion = "26.11";

    users.users.root.linger = true;

    # 開発用シリアルコンソールログイン
    users.users.root.password = "";
    services.getty.autologinUser = "root";
    boot.consoleLogLevel = 7;

    nix.settings.experimental-features = [
      "nix-command"
      "flakes"
    ];

    documentation.enable = false;
  };
}
