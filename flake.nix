{
  description = "Firecracker microVM sandbox image";

  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
    microvm = {
      url = "github:microvm-nix/microvm.nix";
      inputs.nixpkgs.follows = "nixpkgs";
    };
  };

  outputs =
    { self, nixpkgs, microvm }:
    let
      inherit (nixpkgs) lib;
      linuxSystems = [
        "x86_64-linux"
        "aarch64-linux"
      ];
      allSystems = linuxSystems ++ [ "aarch64-darwin" ];

      mkSandbox =
        system:
        lib.nixosSystem {
          inherit system;
          modules = [
            microvm.nixosModules.microvm
            ./nix/guest
          ];
        };
    in
    {
      nixosConfigurations = lib.listToAttrs (
        map (system: lib.nameValuePair "sandbox-${system}" (mkSandbox system)) linuxSystems
      );

      packages = lib.genAttrs linuxSystems (
        system:
        let
          inherit (self.nixosConfigurations."sandbox-${system}".config) microvm;
        in
        {
          default = microvm.declaredRunner;
          runner = microvm.declaredRunner;
          selkies = nixpkgs.legacyPackages.${system}.callPackage ./nix/pkgs/selkies { };
        }
      );

      devShells = lib.genAttrs allSystems (
        system:
        let
          pkgs = nixpkgs.legacyPackages.${system};
        in
        {
          default = pkgs.mkShellNoCC {
            packages =
              if pkgs.stdenv.isDarwin then
                [
                  pkgs.lima
                  pkgs.jq
                ]
              else
                [
                  pkgs.firecracker
                  pkgs.jq
                  pkgs.curl
                  pkgs.socat
                  pkgs.iproute2
                  pkgs.nftables
                ];
          };
        }
      );
    };
}
