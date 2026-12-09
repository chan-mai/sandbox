{ config, pkgs, ... }:
let
  agent = pkgs.callPackage ../pkgs/sandbox-agent { };
  # orchestratorのsandbox.AgentPortと一致
  port = 10001;
  socket = "/run/sandbox-agent/agent.sock";
  # VM単位の環境変数の反映先
  desktopUnits = "${config.sandbox.desktopUser}:xfce-session.service,${config.users.users.browser.name}:chromium.service";
in
{
  # ゲスト内TCP非公開, Webページからの要求防止
  systemd.services.sandbox-agent = {
    description = "Sandbox guest agent";
    wantedBy = [ "multi-user.target" ];
    serviceConfig = {
      ExecStart = "${agent}/bin/sandbox-agent -listen ${socket} -shell ${pkgs.bashInteractive}/bin/bash -xdotool ${pkgs.xdotool}/bin/xdotool -ffmpeg ${pkgs.ffmpeg-full}/bin/ffmpeg -xclip ${pkgs.xclip}/bin/xclip -systemctl ${pkgs.systemd}/bin/systemctl -desktop-units ${desktopUnits}";
      RuntimeDirectory = "sandbox-agent";
      RuntimeDirectoryMode = "0700";
      Restart = "always";
      # エージェント再起動時の利用者プロセス維持
      KillMode = "process";
    };
  };

  # 既定のタイトル消去シーケンスのexec出力混入防止
  programs.bash.logout = ''
    if [ -t 1 ]; then
      printf '\e]0;\a'
    fi
  '';

  systemd.services.sandbox-agent-vsock = {
    description = "Sandbox guest agent over vsock";
    wantedBy = [ "multi-user.target" ];
    requires = [ "sandbox-agent.service" ];
    after = [ "sandbox-agent.service" ];
    serviceConfig = {
      ExecStart = "${pkgs.socat}/bin/socat VSOCK-LISTEN:${toString port},fork,reuseaddr UNIX-CONNECT:${socket}";
      Restart = "always";
    };
  };
}
