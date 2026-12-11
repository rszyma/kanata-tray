self:
{
  pkgs,
  lib,
  config,
  ...
}:
let
  inherit (lib)
    mkIf
    mkDefault
    mkOption
    mkEnableOption
    mkPackageOption
    ;
  tomlFormat = pkgs.formats.toml { };
  cfg = config.services.kanata-tray;
  port = toString cfg.settings.general.control_server_port;

  configDir = pkgs.linkFarm "kanata-tray-config" {
    "kanata-tray.toml" = tomlFormat.generate "kanata-tray.toml" cfg.settings;
  };
in
{
  options.services.kanata-tray = {
    enable = mkEnableOption ''
      kanata-tray as a system service (`kanata-tray --daemon`) that runs kanata,
      with the tray icon (`kanata-tray --ui`) as a separate user service
    '';

    package = mkPackageOption self.packages.${pkgs.stdenv.hostPlatform.system} "kanata-tray" { };

    kanataPackage = mkPackageOption pkgs "kanata" { };

    settings = mkOption {
      type = tomlFormat.type;
      default = { };
      example = lib.literalExpression ''
        {
          presets."Default Preset" = {
            kanata_config = ./kanata.kbd;
            autorun = true;
          };
        }
      '';
      description = ''
        The daemon's {file}`kanata-tray.toml`. The control server is always
        enabled, and `kanata_executable` defaults to {option}`kanataPackage`.

        kanata, hooks and kanata's `cmd` actions run as an unprivileged dynamic
        user in a sandbox: they can read the Nix store but not {file}`/home`,
        and have no network access other than localhost. Put kanata configs in
        the store (e.g. a path literal or `pkgs.writeText`). Programs that
        hooks call need to be added to `systemd.services.kanata-tray.path`.

        See <https://github.com/rszyma/kanata-tray?tab=readme-ov-file#configuration>
        for the options.
      '';
    };

    ui.enable = mkEnableOption "the tray icon as a user service in graphical sessions" // {
      default = true;
    };
  };

  config = mkIf cfg.enable {
    services.kanata-tray.settings = {
      general = {
        control_server_enable = true;
        control_server_port = mkDefault 8100;
      };
      defaults = {
        kanata_executable = mkDefault (lib.getExe cfg.kanataPackage);
        hooks.cmd_template = mkDefault [
          (lib.getExe pkgs.bash)
          "-c"
          "{}"
        ];
      };
    };

    hardware.uinput.enable = true;

    environment.systemPackages = [ cfg.package ];

    systemd.services.kanata-tray = {
      description = "kanata-tray daemon";
      wantedBy = [ "multi-user.target" ];
      environment = {
        KANATA_TRAY_CONFIG_DIR = "${configDir}";
        KANATA_TRAY_LOG_DIR = "/var/log/kanata-tray";
      };
      serviceConfig = {
        ExecStart = "${cfg.package}/bin/kanata-tray --daemon";
        Restart = "on-failure";
        # SIGTERM only to the daemon, so it can stop kanata and run the
        # post-stop hooks; whatever is left gets SIGKILL after the timeout.
        KillMode = "mixed";

        DynamicUser = true;
        SupplementaryGroups = with config.users.groups; [
          input.name
          uinput.name
        ];
        LogsDirectory = "kanata-tray";

        # Hardening, same as nixpkgs' services.kanata, with networking always
        # on for the control server and kanata's TCP port.
        DeviceAllow = [
          "/dev/uinput rw"
          "char-input r"
        ];
        DevicePolicy = "closed";
        CapabilityBoundingSet = [ "" ];
        IPAddressAllow = [ "localhost" ];
        IPAddressDeny = [ "any" ];
        LockPersonality = true;
        MemoryDenyWriteExecute = true;
        PrivateUsers = true;
        ProcSubset = "pid";
        ProtectClock = true;
        ProtectControlGroups = true;
        ProtectHome = true;
        ProtectHostname = true;
        ProtectKernelLogs = true;
        ProtectKernelModules = true;
        ProtectKernelTunables = true;
        ProtectProc = "invisible";
        RestrictAddressFamilies = [
          "AF_UNIX"
          "AF_INET"
          "AF_INET6"
        ];
        RestrictNamespaces = true;
        RestrictRealtime = true;
        SystemCallArchitectures = [ "native" ];
        SystemCallFilter = [
          "@system-service"
          "~@privileged"
          "~@resources"
        ];
        UMask = "0077";
      };
    };

    systemd.user.services.kanata-tray-ui = mkIf cfg.ui.enable {
      description = "kanata-tray tray icon";
      wantedBy = [ "graphical-session.target" ];
      partOf = [ "graphical-session.target" ];
      after = [ "graphical-session.target" ];
      environment.KANATA_TRAY_LOG_DIR = "%L/kanata-tray";
      serviceConfig = {
        ExecStart = "${cfg.package}/bin/kanata-tray --ui --connect 127.0.0.1:${port}";
        Restart = "on-failure";
        LogsDirectory = "kanata-tray";
      };
    };
  };
}
