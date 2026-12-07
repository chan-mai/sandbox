{ config, lib, ... }:
let
  cfg = config.sandbox.network;
in
{
  options.sandbox.network = {
    hostAddress = lib.mkOption {
      type = lib.types.str;
      default = "172.16.0.1";
      description = "Host side address of the TAP device, used as the guest's gateway.";
    };
    guestAddress = lib.mkOption {
      type = lib.types.str;
      default = "172.16.0.2";
      description = "Guest address on the TAP link.";
    };
    prefixLength = lib.mkOption {
      type = lib.types.int;
      default = 30;
      description = "Prefix length of the TAP link.";
    };
  };

  config = {
    networking.useDHCP = false;
    networking.useNetworkd = true;

    systemd.network.networks."10-uplink" = {
      matchConfig.MACAddress = "02:00:00:00:00:02";
      address = [ "${cfg.guestAddress}/${toString cfg.prefixLength}" ];
      routes = [ { Gateway = cfg.hostAddress; } ];
      # egressプロキシのDNSへ転送
      dns = [ cfg.hostAddress ];
    };

    # ホスト側nftablesで外向き通信を制御
    networking.firewall.enable = false;
  };
}
