{
  networking.useDHCP = false;
  networking.useNetworkd = true;

  systemd.network.networks."10-uplink" = {
    matchConfig.MACAddress = "02:00:00:00:00:02";
    address = [ "172.16.0.2/30" ];
    routes = [ { Gateway = "172.16.0.1"; } ];
    dns = [ "1.1.1.1" ];
  };

  # ホスト側nftablesで外向き通信を制御
  networking.firewall.enable = false;
}
