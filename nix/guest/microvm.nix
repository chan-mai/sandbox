{
  # activationのホームディレクトリ作成より先にマウント
  fileSystems."/root".neededForBoot = true;
  fileSystems."/home/browser".neededForBoot = true;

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

    volumes = [
      {
        image = "home.img";
        mountPoint = "/root";
        size = 8192;
      }
      {
        image = "browser-home.img";
        mountPoint = "/home/browser";
        size = 4096;
      }
      {
        image = "nix-rw.img";
        mountPoint = "/nix/.rw-store";
        size = 8192;
      }
      {
        image = "docker.img";
        mountPoint = "/var/lib/docker";
        size = 16384;
      }
    ];

    writableStoreOverlay = "/nix/.rw-store";
  };
}
