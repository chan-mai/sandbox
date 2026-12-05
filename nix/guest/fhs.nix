{
  lib,
  pkgs,
  ...
}:
let
  ldLibraryPath = "/run/current-system/sw/share/nix-ld/lib";

  # Playwright等の配布ブラウザ, GUIアプリの依存込み
  libraries =
    p: with p; [
      stdenv.cc.cc
      zlib
      zstd
      bzip2
      xz
      openssl
      curl
      libffi
      gmp
      ncurses
      sqlite
      icu
      krb5
      libcap
      libsecret
      glib
      dbus
      expat
      nss
      nspr
      cups
      alsa-lib
      libpulseaudio
      at-spi2-atk
      at-spi2-core
      gtk3
      gdk-pixbuf
      pango
      cairo
      harfbuzz
      fontconfig
      freetype
      libpng
      libjpeg
      libdrm
      libgbm
      libGL
      vulkan-loader
      libxkbcommon
      libx11
      libxcb
      libxext
      libxfixes
      libxrandr
      libxrender
      libxi
      libxcursor
      libxcomposite
      libxdamage
      libxtst
      libxscrnsaver
      libxshmfence
    ];

  pkgs32 = pkgs.pkgsi686Linux;
  libraries32 = pkgs.buildEnv {
    name = "nix-ld-libraries-i686";
    pathsToLink = [ "/lib" ];
    paths = map lib.getLib (
      with pkgs32;
      [
        stdenv.cc.cc
        zlib
        zstd
        bzip2
        xz
        openssl
        curl
        libffi
        ncurses
        glib
        dbus
        alsa-lib
        libpulseaudio
        fontconfig
        freetype
        libGL
        libx11
        libxcb
        libxext
        libxfixes
        libxrandr
        libxrender
        libxi
        libxcursor
      ]
    );
    ignoreCollisions = true;
  };

  # pipのwheel内の共有ライブラリ解決用, venv経由時含む
  python = pkgs.symlinkJoin {
    name = "python3-nix-ld-${pkgs.python3.version}";
    paths = [ pkgs.python3 ];
    nativeBuildInputs = [ pkgs.makeWrapper ];
    postBuild = ''
      for f in $out/bin/python3 $out/bin/python${pkgs.python3.pythonVersion}; do
        wrapProgram $f --suffix LD_LIBRARY_PATH : ${ldLibraryPath}
      done
    '';
  };

  # shebangの記述頻度の高いパス
  interpreters = {
    "/bin/bash" = "bash";
    "/usr/bin/bash" = "bash";
    "/usr/bin/python3" = "python3";
    "/usr/bin/python" = "python3";
    "/usr/bin/node" = "node";
    "/usr/bin/perl" = "perl";
  };
in
{
  programs.nix-ld = {
    enable = true;
    libraries = libraries pkgs;
  };

  environment.ldso32 = lib.mkIf pkgs.stdenv.hostPlatform.isx86_64 "${pkgs32.nix-ld}/libexec/nix-ld";
  environment.sessionVariables = lib.mkMerge [
    {
      # 依存検査のlddがNIX_LD_LIBRARY_PATH非参照
      PLAYWRIGHT_SKIP_VALIDATE_HOST_REQUIREMENTS = "1";
    }
    (lib.mkIf pkgs.stdenv.hostPlatform.isx86_64 {
      NIX_LD_i686_linux = pkgs32.stdenv.cc.bintools.dynamicLinker;
      NIX_LD_LIBRARY_PATH_i686_linux = "${libraries32}/lib";
    })
  ];

  environment.systemPackages = [ (lib.hiPrio python) ];

  systemd.tmpfiles.rules = lib.mapAttrsToList (
    path: bin: "L+ ${path} - - - - /run/current-system/sw/bin/${bin}"
  ) interpreters;
}
