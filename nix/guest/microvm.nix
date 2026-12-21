{
  # activationのホームディレクトリ作成より先にマウント
  fileSystems."/root" = {
    device = "tmpfs";
    fsType = "tmpfs";
    options = [ "size=50%" "mode=0700" ];
    neededForBoot = true;
  };
  fileSystems."/home/browser" = {
    device = "tmpfs";
    fsType = "tmpfs";
    options = [ "size=50%" "mode=0755" ];
    neededForBoot = true;
  };
  fileSystems."/nix/.rw-store" = {
    device = "tmpfs";
    fsType = "tmpfs";
    options = [ "size=50%" "mode=0755" ];
    neededForBoot = true;
  };
  fileSystems."/var/lib/docker" = {
    device = "tmpfs";
    fsType = "tmpfs";
    options = [ "size=50%" "mode=0710" ];
  };

  microvm = {
    hypervisor = "firecracker";
    vcpu = 2;
    mem = 4096;
    socket = "api.sock";
    firecracker.driveIoEngine = "Sync";

    vsock.cid = 3;

    interfaces = [
      {
        type = "tap";
        id = "sbx-tap0";
        mac = "02:00:00:00:00:02";
      }
    ];

    writableStoreOverlay = "/nix/.rw-store";
  };
}
