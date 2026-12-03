self:
{ config, lib, pkgs, ... }:

let
  cfg = config.services.karabiner-profile-manager;

  args =
    [
      "watch"
      "--external-profile"
      cfg.externalProfile
      "--builtin-profile"
      cfg.builtinProfile
    ]
    ++ (lib.concatMap (d: [ "--device" d ]) cfg.devices)
    ++ lib.optionals (cfg.karabinerCli != null) [
      "--karabiner-cli"
      cfg.karabinerCli
    ]
    ++ [
      "--debounce"
      cfg.debounce
      "--settle"
      cfg.settle
    ]
    ++ lib.optionals cfg.switchOnStartup [ "--switch-on-startup" ]
    ++ [
      "--guard-max"
      (toString cfg.guardMax)
      "--guard-window"
      cfg.guardWindow
      "--guard-pause"
      cfg.guardPause
    ]
    ++ cfg.extraArgs;
in
{
  options.services.karabiner-profile-manager = {
    enable = lib.mkEnableOption "karabiner-profile-manager, a daemon that switches Karabiner-Elements profiles when an external keyboard is connected or disconnected";

    package = lib.mkOption {
      type = lib.types.package;
      default = self.packages.${pkgs.stdenv.hostPlatform.system}.karabiner-profile-manager;
      description = "The karabiner-profile-manager package to use.";
    };

    externalProfile = lib.mkOption {
      type = lib.types.str;
      description = "Karabiner-Elements profile to activate when a matched external keyboard is present.";
    };

    builtinProfile = lib.mkOption {
      type = lib.types.str;
      description = "Karabiner-Elements profile to activate when the matched external keyboard is absent.";
    };

    devices = lib.mkOption {
      type = lib.types.listOf lib.types.str;
      default = [ ];
      description = ''
        Allowlist of target devices, each as "vendor:product" in decimal.
        Required and must be non-empty when enabled - see the assertion
        below for why an allowlist is mandatory.
      '';
    };

    karabinerCli = lib.mkOption {
      type = lib.types.nullOr lib.types.str;
      default = null;
      description = ''
        Path to karabiner_cli. When null, the daemon finds it itself: inside
        the app bundle (Karabiner-Elements 17 and later) or under
        Application Support (earlier versions).
      '';
    };

    debounce = lib.mkOption {
      type = lib.types.str;
      default = "1s";
      description = "Device state must hold this long before acting.";
    };

    settle = lib.mkOption {
      type = lib.types.str;
      default = "3s";
      description = "Ignore device events for this long after switching.";
    };

    switchOnStartup = lib.mkOption {
      type = lib.types.bool;
      default = true;
      description = "Match current state once at startup.";
    };

    guardMax = lib.mkOption {
      type = lib.types.int;
      default = 5;
      description = "Pause if more than this many switches occur in guardWindow.";
    };

    guardWindow = lib.mkOption {
      type = lib.types.str;
      default = "1m";
      description = "Guard observation window.";
    };

    guardPause = lib.mkOption {
      type = lib.types.str;
      default = "5m";
      description = "How long to pause when the guard trips.";
    };

    logFile = lib.mkOption {
      type = lib.types.nullOr lib.types.str;
      default = null;
      description = "Path to log stdout/stderr to. When null, launchd's defaults apply.";
    };

    extraArgs = lib.mkOption {
      type = lib.types.listOf lib.types.str;
      default = [ ];
      description = "Extra arguments appended to the command line.";
    };

    commonFile = lib.mkOption {
      # Deliberately str, not path: a path literal would be copied into
      # /nix/store, and `capture` must be able to write this file back. apply
      # and capture have to name the SAME mutable file, so keep the raw path.
      type = lib.types.nullOr lib.types.str;
      default = null;
      example = "/Users/you/dotfiles/karabiner/profile-common.json";
      description = ''
        Path to profile-common.json to apply at activation. Required when
        applyOnActivation is true. Holds the config shared by all profiles
        (simple_modifications, complex_modifications, fn_function_keys,
        devices) - produced by this tool's `init`/`capture` subcommands, not
        hand-authored.

        Give an absolute path to the real file in your configuration
        repository, not a Nix path literal: `capture` writes to this same
        path, and a /nix/store copy is read-only.
      '';
    };

    profilesFile = lib.mkOption {
      # str for the same reason as commonFile above: `capture` writes it.
      type = lib.types.nullOr lib.types.str;
      default = null;
      example = "/Users/you/dotfiles/karabiner/profiles.json";
      description = ''
        Path to profiles.json to apply at activation. Required when
        applyOnActivation is true. Holds per-profile variants only (name,
        virtual_hid_keyboard) - produced by this tool's `init`/`capture`
        subcommands, since virtual_hid_keyboard values come from Karabiner
        itself and must never be hand-authored.
      '';
    };

    karabinerJson = lib.mkOption {
      type = lib.types.str;
      default = "${config.home.homeDirectory}/.config/karabiner/karabiner.json";
      description = ''
        Path to Karabiner's own karabiner.json. This is the generated result
        that `apply` writes and Karabiner reads/mutates at runtime (it also
        holds the machine-local "selected" profile) - it is intentionally
        not managed via home.file/xdg.configFile, since those create
        read-only store symlinks and Karabiner must be able to write here.
      '';
    };

    applyOnActivation = lib.mkOption {
      type = lib.types.bool;
      default = true;
      description = ''
        Whether to run `apply` during home-manager activation to regenerate
        karabinerJson from commonFile and profilesFile.
      '';
    };
  };

  config = lib.mkIf cfg.enable {
    assertions = [
      {
        assertion = cfg.devices != [ ];
        message = ''
          services.karabiner-profile-manager.devices must be non-empty.

          On a real machine several non-keyboard devices (wireless dongle
          receivers, tablet shortcut remotes, the Touch Bar) enumerate as
          keyboards, so matching "any external keyboard" causes spurious
          profile switching. An explicit device allowlist is mandatory.
        '';
      }
      {
        assertion = !cfg.applyOnActivation || (cfg.commonFile != null && cfg.profilesFile != null);
        message = ''
          services.karabiner-profile-manager.commonFile and .profilesFile
          are required when applyOnActivation is true (the default).
        '';
      }
    ];

    launchd.agents.karabiner-profile-manager = {
      enable = true;
      config = {
        ProgramArguments = [ (lib.getExe cfg.package) ] ++ args;
        RunAtLoad = true;
        KeepAlive = true;
        ProcessType = "Background";
      }
      // lib.optionalAttrs (cfg.logFile != null) {
        StandardOutPath = cfg.logFile;
        StandardErrorPath = cfg.logFile;
      };
    };

    home.activation.karabinerProfileManagerApply =
      lib.mkIf cfg.applyOnActivation
        (lib.hm.dag.entryAfter [ "writeBoundary" ] ''
          applyExe=${lib.escapeShellArg (lib.getExe cfg.package)}
          set +e
          "$applyExe" apply \
            --common ${lib.escapeShellArg cfg.commonFile} \
            --profiles ${lib.escapeShellArg cfg.profilesFile} \
            --karabiner ${lib.escapeShellArg cfg.karabinerJson}
          applyExitCode=$?
          set -e

          if [ "$applyExitCode" -eq 0 ]; then
            :
          elif [ "$applyExitCode" -eq 3 ]; then
            echo ""
            echo "########################################################"
            echo "# karabiner-profile-manager: LOCAL DRIFT DETECTED"
            echo "#"
            echo "# Your existing karabiner.json has edits (made via the"
            echo "# Karabiner GUI) that are not captured in ${cfg.commonFile}"
            echo "# / ${cfg.profilesFile}."
            echo "#"
            echo "# Run 'karabiner-profile-manager capture' to keep those"
            echo "# edits, or 'karabiner-profile-manager apply --force' to"
            echo "# discard them and overwrite with the managed config."
            echo "#"
            echo "# karabiner.json was NOT changed; your existing config"
            echo "# keeps working."
            echo "########################################################"
            echo ""
          else
            echo "karabiner-profile-manager apply failed with exit code $applyExitCode" >&2
            exit "$applyExitCode"
          fi
        '');
  };
}
