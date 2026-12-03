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

        # `version` below is a human-facing label only: it is maintained by
        # hand and can drift from the source it is built from. The commit
        # injected into main.commit is the authoritative identity of a
        # build, and it is what a bug report should be triaged on.
        version = "0.2.0";

        # shortRev exists only for a clean git source; a dirty checkout
        # exposes dirtyShortRev instead, and a tarball input has neither.
        commit = self.shortRev or self.dirtyShortRev or "unknown";

        karabiner-profile-manager = pkgs.buildGoModule {
          pname = "karabiner-profile-manager";
          inherit version;

          src = self;

          ldflags = [
            "-s"
            "-w"
            "-X main.version=${version}"
            "-X main.commit=${commit}"
            "-X main.channel=nix"
          ];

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
