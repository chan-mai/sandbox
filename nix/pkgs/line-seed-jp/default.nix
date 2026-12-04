{
  lib,
  stdenvNoCC,
  fetchurl,
}:
let
  rev = "50f6edd14f3b6b4c4f56ae2ac86f4715554dd4d6";
  fetch =
    name: hash:
    fetchurl {
      url = "https://raw.githubusercontent.com/google/fonts/${rev}/ofl/lineseedjp/${name}";
      inherit hash;
    };
  fonts = [
    (fetch "LINESeedJP-Thin.ttf" "sha256-Hxd3q0Pi5hw5+Rvu8tMFh3UIU5/sT893D7qGKQpDlnk=")
    (fetch "LINESeedJP-Regular.ttf" "sha256-W9QjaI4DJEKzd+FGh6Yp57JCmZjBC5sGk2U35yY0k6U=")
    (fetch "LINESeedJP-Bold.ttf" "sha256-U0kPQ3r4ktKufPO9xevvnbM97RGdKlOm1EesRR1h+9c=")
    (fetch "LINESeedJP-ExtraBold.ttf" "sha256-ZJhJ6eaIG+Jax79bAunqjZjh2/3/xUFnhDGXMZaeSKs=")
  ];
  license = fetch "OFL.txt" "sha256-HPw3Ut3Qdrx9RhtmgOQqNF8lefkTGfoEGSt1SzuZP2U=";
in
stdenvNoCC.mkDerivation {
  pname = "line-seed-jp";
  version = "0-unstable-${builtins.substring 0 7 rev}";

  dontUnpack = true;

  installPhase = ''
    runHook preInstall
    install -Dm644 -t $out/share/fonts/truetype ${lib.concatStringsSep " " fonts}
    for f in $out/share/fonts/truetype/*; do
      mv "$f" "$out/share/fonts/truetype/$(basename "$f" | cut -d- -f2-)"
    done
    install -Dm644 ${license} $out/share/licenses/line-seed-jp/OFL.txt
    runHook postInstall
  '';

  meta = {
    description = "LINE Seed JP typeface";
    homepage = "https://fonts.google.com/specimen/LINE+Seed+JP";
    license = lib.licenses.ofl;
    platforms = lib.platforms.all;
  };
}
