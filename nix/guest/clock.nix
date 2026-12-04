{ pkgs, ... }:
let
  # orchestratorのsandbox.ClockPortと一致
  port = 10000;
  setClock = pkgs.writeShellScript "sandbox-set-clock" ''
    read -r ns || exit 1
    case "$ns" in
      "" | *[!0-9]*)
        echo "invalid time"
        exit 1
        ;;
    esac
    ${pkgs.coreutils}/bin/date -u -s "@$((ns / 1000000000)).$(printf %09d $((ns % 1000000000)))" >/dev/null && echo ok
  '';
in
{
  # スナップショット復帰後の時計はスナップショット作成時刻から再開
  systemd.services.sandbox-clock = {
    description = "Set guest clock from host over vsock";
    wantedBy = [ "multi-user.target" ];
    serviceConfig = {
      ExecStart = "${pkgs.socat}/bin/socat VSOCK-LISTEN:${toString port},fork,reuseaddr EXEC:${setClock}";
      Restart = "always";
    };
  };
}
