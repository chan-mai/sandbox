{
  lib,
  stdenv,
  fetchFromGitHub,
  buildNpmPackage,
  fetchNpmDeps,
  rustPlatform,
  pkg-config,
  cmake,
  nasm,
  perl,
  x264,
  x265,
  libvpx,
  svt-av1,
  dav1d,
  libde265,
  libjpeg_turbo,
  libopus,
  libpulseaudio,
  libxcb,
  libxkbcommon,
  wayland,
  libinput,
  systemdLibs,
  libgbm,
  libglvnd,
  libdrm,
  pixman,
  seatd,
  aws-lc,
}:
let
  version = "2.3.0";

  src = fetchFromGitHub {
    owner = "selkies-project";
    repo = "selkies";
    tag = version;
    hash = "sha256-re5FlisJwMJBPfEVricVSYjiAbztkp5ZLELDcMJHVc8=";
  };

  webCore = buildNpmPackage {
    pname = "selkies-web-core";
    inherit version src;
    sourceRoot = "${src.name}/web/selkies-web-core";
    npmDepsHash = "sha256-HwJTTtCUxHsQO5bBx/3YrudOa4MmP8HXNU+POuWHGn8=";
    # postbuildのgendb.tsのネットワーク取得回避
    buildPhase = ''
      runHook preBuild
      npx vite build
      runHook postBuild
    '';
    installPhase = ''
      runHook preInstall
      cp -r dist $out
      runHook postInstall
    '';
  };

  web = buildNpmPackage {
    pname = "selkies-web";
    inherit version src;
    npmRoot = "web/selkies-dashboard";
    npmDeps = fetchNpmDeps {
      name = "selkies-dashboard-npm-deps";
      src = "${src}/web/selkies-dashboard";
      hash = "sha256-DonDU3rP5ST6tGkosnHNGuZB/Nqf33AhjdWXtjnGLWI=";
    };
    env.SELKIES_INJECT = "1";
    preBuild = ''
      mkdir -p web/selkies-web-core
      cp -r ${webCore} web/selkies-web-core/dist
      chmod -R u+w web/selkies-web-core/dist
      cd web/selkies-dashboard
    '';
    # tsc -bはweb-coreのnode_modulesを参照
    buildPhase = ''
      runHook preBuild
      node copy-core.ts
      npx vite build
      node copy-assets.ts
      runHook postBuild
    '';
    installPhase = ''
      runHook preInstall
      cd ../..
      mkdir -p $out
      cp -r web/selkies-dashboard/dist/. $out/
      printf '%s' '{"name":"Selkies","short_name":"Selkies","display":"fullscreen","background_color":"#000000","theme_color":"#000000","icons":[{"src":"icon-512.png","type":"image/png","sizes":"512x512"}],"start_url":"."}' > $out/manifest.json
      cp docs/assets/logo/icon-512x512.png $out/icon-512.png
      cp docs/assets/logo/favicon.ico $out/favicon.ico
      test -f $out/index.html
      runHook postInstall
    '';
  };
in
rustPlatform.buildRustPackage {
  pname = "selkies";
  inherit version src;

  cargoHash = "sha256-p49G0h8Pv2IgcUkp19yXjK0EJuz3O01LwyyMguTMiOs=";

  cargoBuildFlags = [
    "-p"
    "selkies"
  ];
  doCheck = false;

  nativeBuildInputs = [
    pkg-config
    cmake
    nasm
    perl
    rustPlatform.bindgenHook
  ];

  buildInputs = [
    x264
    x265
    libvpx
    svt-av1
    dav1d
    libde265
    libjpeg_turbo
    libopus
    libpulseaudio
    libxcb
    libxkbcommon
    wayland
    libinput
    systemdLibs
    libgbm
    libglvnd
    libdrm
    pixman
    seatd
    aws-lc
  ];

  dontUseCmakeConfigure = true;

  env.SELKIES_WEB_DIST = "${web}";

  passthru = { inherit web webCore; };

  meta = {
    description = "Browser-based remote desktop streaming server";
    homepage = "https://github.com/selkies-project/selkies";
    license = lib.licenses.mpl20;
    platforms = lib.platforms.linux;
    mainProgram = "selkies";
  };
}
