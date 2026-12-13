# nix build --impure --file release.nix --argstr version <v> --argstr gatewayBinary <path> --argstr webDir <path> gateway
{
  version,
  gatewayBinary,
  webDir,
  system ? builtins.currentSystem,
}:
let
  flake = builtins.getFlake (toString ../../..);
  pkgs = flake.inputs.nixpkgs.legacyPackages.${system};
in
pkgs.callPackage ./. {
  inherit version;
  gatewayBinary = builtins.path { path = gatewayBinary; };
  webDir = builtins.path {
    path = webDir;
    name = "web";
  };
}
