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

      # packageの既定値はこのflakeのパッケージ
      nixosModules =
        let
          withPackage =
            name: module:
            { pkgs, ... }:
            {
              imports = [ module ];
              services."sandbox-${name}".package =
                lib.mkDefault
                  self.packages.${pkgs.stdenv.hostPlatform.system}.${name};
            };
        in
        rec {
          gateway = withPackage "gateway" ./nix/modules/gateway.nix;
          orchestrator = withPackage "orchestrator" ./nix/modules/orchestrator.nix;
          web = ./nix/modules/web.nix;
          default = {
            imports = [
              gateway
              orchestrator
              web
            ];
          };
        };

      packages = lib.genAttrs linuxSystems (
        system:
        let
          pkgs = nixpkgs.legacyPackages.${system};
          inherit (self.nixosConfigurations."sandbox-${system}".config) microvm sandbox boot;
          image = pkgs.callPackage ./nix/pkgs/sandbox-image {
            runner = microvm.declaredRunner;
            firecracker = pkgs.pkgsStatic.firecracker;
            inherit (microvm) volumes;
            kernelVersion = boot.kernelPackages.kernel.version;
            network = {
              tap = (lib.head microvm.interfaces).id;
              hostAddress = "${sandbox.network.hostAddress}/${toString sandbox.network.prefixLength}";
            };
          };
        in
        {
          default = microvm.declaredRunner;
          runner = microvm.declaredRunner;
          inherit image;
          orchestrator = pkgs.callPackage ./nix/pkgs/orchestrator { inherit image; };
          gateway = pkgs.callPackage ./nix/pkgs/gateway { };
          selkies = pkgs.callPackage ./nix/pkgs/selkies { };
          agent = pkgs.callPackage ./nix/pkgs/sandbox-agent { };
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
                  pkgs.nodejs_26
                ]
              else
                [
                  pkgs.firecracker
                  pkgs.go
                  pkgs.jq
                  pkgs.curl
                  pkgs.socat
                  pkgs.iproute2
                  pkgs.nftables
                  pkgs.nodejs_26
                ];
          };
        }
      );
    };
}
