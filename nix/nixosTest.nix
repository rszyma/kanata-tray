self:
let
  common =
    { pkgs, ... }:
    {
      imports = [ self.nixosModules.kanata-tray ];
      services.kanata-tray = {
        enable = true;
        settings.presets.test = {
          autorun = true;
          kanata_config = pkgs.writeText "test.kbd" ''
            (defsrc a)
            (deflayer base b)
          '';
        };
      };
      environment.systemPackages = [
        pkgs.curl
        pkgs.socat
      ];
    };
in
{
  name = "kanata-tray-nixos-module";

  nodes.machine =
    { pkgs, ... }:
    {
      imports = [ common ];
      # no kanata-tray.toml or status_icons/: the module adds them
      services.kanata-tray.ui.configDir = pkgs.writeTextDir "icons/README" "";
    };

  nodes.isolated = {
    imports = [ common ];
    services.kanata-tray.unixSockets.enable = true;
    users.users.member = {
      isNormalUser = true;
      extraGroups = [ "kanata-tray-users" ];
    };
    users.users.other.isNormalUser = true;
  };

  testScript = ''
    def wait_for_status(node, events, status):
        # The first line of /events is a snapshot of all presets. The stream stays open, so curl
        # always times out.
        node.wait_until_succeeds(
            f"({events} || true) | head -n1 | grep -q '\"status\":\"{status}\"'",
            timeout=30,
        )

    tcp_events = "curl -sN --max-time 2 127.0.0.1:8100/events"
    socket_events = "curl -sN --max-time 2 --unix-socket /run/kanata-tray/control.sock localhost/events"
    member_events = f"runuser -u member -- {socket_events}"

    start_all()
    machine.wait_for_unit("kanata-tray.service")
    wait_for_status(machine, tcp_events, "running")

    # kanata runs as the daemon's dynamic user, not root
    machine.succeed("test \"$(ps -o user= -C kanata)\" != root")

    machine.succeed("curl -sf 127.0.0.1:8100/stop_all")
    wait_for_status(machine, tcp_events, "idle")
    machine.succeed("curl -sf 127.0.0.1:8100/start_all_default")
    machine.wait_until_succeeds("pgrep -x kanata", timeout=30)

    machine.systemctl("stop kanata-tray.service")
    machine.fail("pgrep -x kanata")
    # the daemon stopped kanata itself, before systemd had to kill it
    machine.fail("journalctl -u kanata-tray.service | grep -q SIGKILL")

    machine.succeed("test -e /etc/systemd/user/kanata-tray-ui.service")
    ui_config_dir = machine.succeed(
        "grep -oP 'KANATA_TRAY_CONFIG_DIR=\\K[^\"]+' /etc/systemd/user/kanata-tray-ui.service"
    ).strip()
    machine.succeed(f"test -f {ui_config_dir}/kanata-tray.toml")
    machine.succeed(f"test -d {ui_config_dir}/icons -a -d {ui_config_dir}/status_icons")

    isolated.wait_for_unit("kanata-tray-control.socket")
    wait_for_status(isolated, member_events, "running")
    isolated.fail(f"({tcp_events} || true) | grep -q snapshot")
    isolated.fail(f"(runuser -u other -- {socket_events} || true) | grep -q snapshot")
    # kanata's TCP server sends the current layer on connect
    isolated.succeed(
        "(timeout 2 runuser -u member -- socat -u UNIX-CONNECT:/run/kanata-tray/kanata-5829.sock - || true)"
        " | head -n1 | grep -q LayerChange"
    )
    # a client that reconnects must not start a stopped daemon
    isolated.succeed("systemctl stop kanata-tray.service")
    isolated.execute(member_events)
    isolated.fail("systemctl is-active kanata-tray.service")
    isolated.succeed("systemctl start kanata-tray.service")
    wait_for_status(isolated, member_events, "running")

    isolated.succeed("grep -q 'connect /run/kanata-tray/control.sock' /etc/systemd/user/kanata-tray-ui.service")
  '';
}
