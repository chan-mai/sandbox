{ config, pkgs, ... }:
let
  display = ":0";
  desktopUserOnly = {
    ConditionUser = config.sandbox.desktopUser;
  };
  wallpaper = pkgs.runCommand "sandbox-wallpaper" { } ''
    install -Dm644 ${./assets/wallpaper.png} $out/share/backgrounds/sandbox/wallpaper.png
  '';
in
{
  hardware.graphics.enable = true;

  services.xserver.desktopManager.xfce.enable = true;
  services.colord.enable = false;

  environment.etc = {
    "xdg/xfce4/xfconf/xfce-perchannel-xml/xfce4-panel.xml".source = ./xfce4-panel.xml;
    # コンポジタ有効時はRANDRリサイズ後にパネル未描画
    "xdg/xfce4/xfconf/xfce-perchannel-xml/xfwm4.xml".text = ''
      <?xml version="1.0" encoding="UTF-8"?>
      <channel name="xfwm4" version="1.0">
        <property name="general" type="empty">
          <property name="use_compositing" type="bool" value="false"/>
        </property>
      </channel>
    '';
    "xdg/xfce4/xfconf/xfce-perchannel-xml/xfce4-desktop.xml".text = ''
      <?xml version="1.0" encoding="UTF-8"?>
      <channel name="xfce4-desktop" version="1.0">
        <property name="backdrop" type="empty">
          <property name="screen0" type="empty">
            <property name="monitorscreen" type="empty">
              <property name="workspace0" type="empty">
                <property name="color-style" type="int" value="0"/>
                <property name="image-style" type="int" value="5"/>
                <property name="last-image" type="string" value="${wallpaper}/share/backgrounds/sandbox/wallpaper.png"/>
              </property>
            </property>
          </property>
        </property>
        <property name="desktop-icons" type="empty">
          <property name="style" type="int" value="0"/>
        </property>
      </channel>
    '';
  };

  environment.systemPackages = [
    wallpaper
    pkgs.xrandr
    (pkgs.makeDesktopItem {
      name = "sandbox-file-manager";
      desktopName = "File Manager";
      exec = "thunar %U";
      icon = "folder";
      categories = [
        "System"
        "FileManager"
      ];
    })
  ];

  fonts = {
    packages = [
      (pkgs.callPackage ../pkgs/line-seed-jp { })
      pkgs.noto-fonts
      pkgs.noto-fonts-cjk-sans
      pkgs.noto-fonts-color-emoji
    ];
    fontconfig.defaultFonts = {
      sansSerif = [
        "LINE Seed JP"
        "Noto Sans CJK JP"
      ];
      serif = [ "Noto Serif CJK JP" ];
      monospace = [ "Noto Sans Mono CJK JP" ];
      emoji = [ "Noto Color Emoji" ];
    };
  };

  # /etc/xdg優先, D-Bus起動のxfconfd等も参照
  environment.etc."environment.d/50-sandbox-desktop.conf".text = ''
    DISPLAY=${display}
    XDG_CONFIG_DIRS=/etc/xdg:/run/current-system/sw/etc/xdg
    XDG_DATA_DIRS=/run/current-system/sw/share
  '';

  systemd.user.services.xvfb = {
    description = "Xvfb virtual display";
    wantedBy = [ "default.target" ];
    unitConfig = desktopUserOnly;
    serviceConfig = {
      ExecStart = "${pkgs.xvfb}/bin/Xvfb ${display} -screen 0 1920x1080x24 +extension RANDR +extension GLX -nolisten tcp";
      Restart = "always";
    };
  };

  systemd.user.services.xfce-session = {
    description = "Xfce session on Xvfb";
    wantedBy = [ "default.target" ];
    requires = [ "xvfb.service" ];
    after = [ "xvfb.service" ];
    unitConfig = desktopUserOnly;
    path = [ "/run/current-system/sw" ];
    serviceConfig = {
      ExecStart = "${pkgs.xfce4-session}/bin/xfce4-session";
      Restart = "always";
    };
  };
}
