{
  description = "A macOS daemon that switches Karabiner-Elements profiles when an external keyboard is connected or disconnected";

  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
    flake-utils.url = "github:numtide/flake-utils";
  };

  outputs = { self, nixpkgs, flake-utils }:
    flake-utils.lib.eachSystem [ "aarch64-darwin" "x86_64-darwin" ] (system:
      let
        pkgs = import nixpkgs { inherit system; };

        # cgo links IOKit + CoreFoundation. Prefer the modern `apple-sdk`
        # package set when this pinned nixpkgs provides it (it bundles the
        # frameworks alongside a matching SDK/clang setup); fall back to the
        # legacy `darwin.apple_sdk.frameworks` attribute otherwise.
        hasAppleSdk = pkgs ? apple-sdk;
        frameworkInputs =
          if hasAppleSdk then
            [ pkgs.apple-sdk ]
          else
            with pkgs.darwin.apple_sdk.frameworks; [ IOKit CoreFoundation ];

        karabiner-profile-manager = pkgs.buildGoModule {
          pname = "karabiner-profile-manager";
          version = "0.1.0";

          src = self;

          # Zero third-party Go dependencies (stdlib + cgo only) - no vendor
          # hash to compute.
          vendorHash = null;

          env.CGO_ENABLED = "1";
          buildInputs = frameworkInputs;

          meta = {
            description = "Switches Karabiner-Elements profiles when an external keyboard is connected or disconnected";
            license = pkgs.lib.licenses.mit;
            platforms = pkgs.lib.platforms.darwin;
            mainProgram = "karabiner-profile-manager";
          };
        };
      in
      {
        packages = {
          default = karabiner-profile-manager;
          karabiner-profile-manager = karabiner-profile-manager;
        };

        devShells.default = pkgs.mkShell {
          # gofmt ships as part of the `go` package.
          packages = [ pkgs.go pkgs.gopls ];
        };
      }
    ) // {
      homeModules.default = import ./nix/hm-module.nix self;
      homeManagerModules.default = self.homeModules.default;
    };
}
