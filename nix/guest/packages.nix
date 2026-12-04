{ pkgs, ... }:
{
  programs.wireshark = {
    enable = true;
    package = pkgs.wireshark;
  };

  virtualisation.docker.enable = true;

  environment.systemPackages = with pkgs; [
    bash-completion
    tmux
    vim
    neovim
    fastfetch
    htop
    btop

    file
    tree
    ripgrep
    fd
    jq
    yq-go
    unzip
    zip
    p7zip
    rsync

    curl
    wget
    openssh
    dnsutils
    iputils
    iproute2
    nmap
    tcpdump
    socat
    netcat-openbsd

    strace
    lsof
    gdb

    git
    gh
    gnumake
    cmake
    pkg-config
    gcc
    sqlite

    python3
    python3Packages.pip
    uv
    nodejs
    pnpm
    go
    rustc
    cargo

    # x11grab対応, 画面録画用
    ffmpeg-full
    imagemagick
    xdotool
    xclip
  ];
}
