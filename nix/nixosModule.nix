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
    types
    ;
  tomlFormat = pkgs.formats.toml { };
  cfg = config.services.kanata-tray;

  configDir = pkgs.linkFarm "kanata-tray-config" {
    "kanata-tray.toml" = tomlFormat.generate "kanata-tray.toml" cfg.settings;
  };

  # The tray icon creates kanata-tray.toml, icons/ and status_icons/ at startup if they are missing,
  # which fails in the read-only store. An empty status_icons/ keeps the built-in status icons.
  uiConfigDir = pkgs.runCommand "kanata-tray-ui-config" { } ''
    cp -r --no-preserve=mode "${cfg.ui.configDir}" $out
    mkdir -p $out/icons $out/status_icons
    touch $out/kanata-tray.toml
  '';

  # Same as nixpkgs' services.kanata, plus networking for the control server and kanata's TCP port.
  hardening = {
    CapabilityBoundingSet = [ "" ];
    LockPersonality = true;
    MemoryDenyWriteExecute = true;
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
  };

  socketDir = "/run/kanata-tray";
  defaultTcpPort = cfg.settings.defaults.tcp_port or 5829;
  # name -> port of each socket that systemd-socket-proxyd forwards into the private network
  proxiedPorts = {
    control = cfg.settings.general.control_server_port;
  }
  // lib.listToAttrs (
    map (port: lib.nameValuePair "kanata-${toString port}" port) (
      lib.unique (
        [ defaultTcpPort ]
        ++ lib.mapAttrsToList (_: preset: preset.tcp_port or defaultTcpPort) (cfg.settings.presets or { })
      )
    )
  );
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
        user in a sandbox, with only localhost for network: they can read the
        Nix store but not {file}`/home`. Put kanata configs in the store (e.g.
        a path literal or `pkgs.writeText`), and programs that hooks call in
        `systemd.services.kanata-tray.path`.

        Without {option}`unixSockets.enable`, any local process can reach the
        control server and kanata's `tcp_port`: start and stop presets, and
        `ReloadFile` a config with `cmd` actions or keylogging (kanata 1.13.0+
        only reloads files passed with `--cfg`).

        See <https://github.com/rszyma/kanata-tray?tab=readme-ov-file#configuration>
        for the options.
      '';
    };

    ui = {
      enable = mkEnableOption "the tray icon as a user service in graphical sessions" // {
        default = true;
      };

      configDir = mkOption {
        type = types.nullOr types.path;
        default = null;
        example = lib.literalExpression "./kanata-tray-ui";
        description = ''
          Config directory for the tray icon instead of {file}`~/.config/kanata-tray`:
          {file}`kanata-tray.toml` (for `layer_icons`), {file}`icons` and
          {file}`status_icons`, all optional.
        '';
      };
    };

    unixSockets = {
      enable = mkEnableOption ''
        a private network for the daemon and kanata, reachable only by
        {option}`unixSockets.group` through {file}`${socketDir}/control.sock`
        and {file}`${socketDir}/kanata-<tcp_port>.sock`. Hooks and `cmd` actions
        lose the host's network, but not Unix sockets on disk
      '';

      group = mkOption {
        type = types.str;
        default = "kanata-tray-users";
        description = "Group allowed to connect to the sockets; add users that run the tray icon to it.";
      };
    };
  };

  config = mkIf cfg.enable (
    lib.mkMerge [
      {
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
          serviceConfig = hardening // {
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

            DeviceAllow = [
              "/dev/uinput rw"
              "char-input r"
            ];
            DevicePolicy = "closed";
            IPAddressAllow = [ "localhost" ];
            IPAddressDeny = [ "any" ];
            PrivateUsers = true;
            UMask = "0077";
            PrivateNetwork = cfg.unixSockets.enable;
          };
        };

        systemd.user.services.kanata-tray-ui = mkIf cfg.ui.enable {
          description = "kanata-tray tray icon";
          wantedBy = [ "graphical-session.target" ];
          partOf = [ "graphical-session.target" ];
          after = [ "graphical-session.target" ];
          # Inherit PATH from the session: the menu opens files with xdg-open.
          enableDefaultPath = false;
          environment = {
            KANATA_TRAY_LOG_DIR = "%L/kanata-tray";
          }
          // lib.optionalAttrs (cfg.ui.configDir != null) {
            KANATA_TRAY_CONFIG_DIR = "${uiConfigDir}";
          };
          serviceConfig = {
            ExecStart = "${cfg.package}/bin/kanata-tray --ui --connect ${
              if cfg.unixSockets.enable then
                "${socketDir}/control.sock"
              else
                "127.0.0.1:${toString cfg.settings.general.control_server_port}"
            }";
            Restart = "on-failure";
            LogsDirectory = "kanata-tray";
          };
        };
      }

      (mkIf cfg.unixSockets.enable {
        users.groups.${cfg.unixSockets.group} = { };

        systemd.sockets = lib.mapAttrs' (
          name: _:
          lib.nameValuePair "kanata-tray-${name}" {
            description = "kanata-tray ${name} socket";
            # Not sockets.target: a client that reconnects would start a stopped daemon.
            wantedBy = [ "kanata-tray.service" ];
            partOf = [ "kanata-tray.service" ];
            listenStreams = [ "${socketDir}/${name}.sock" ];
            socketConfig = {
              SocketGroup = cfg.unixSockets.group;
              SocketMode = "0660";
            };
          }
        ) proxiedPorts;

        systemd.services = lib.mapAttrs' (
          name: port:
          lib.nameValuePair "kanata-tray-${name}" {
            description = "kanata-tray ${name} socket proxy";
            bindsTo = [ "kanata-tray.service" ];
            after = [ "kanata-tray.service" ];
            unitConfig.JoinsNamespaceOf = "kanata-tray.service";
            serviceConfig = hardening // {
              ExecStart = "${config.systemd.package}/lib/systemd/systemd-socket-proxyd 127.0.0.1:${toString port}";
              PrivateNetwork = true;
              DynamicUser = true;
              NoNewPrivileges = true;
              PrivateDevices = true;
            };
          }
        ) proxiedPorts;
      })
    ]
  );
}
