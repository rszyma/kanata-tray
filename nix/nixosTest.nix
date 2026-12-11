self: {
  name = "kanata-tray-nixos-module";

  nodes.machine = { pkgs, ... }: {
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
    environment.systemPackages = [ pkgs.curl ];
  };

  testScript = ''
    def wait_for_status(status):
        # The first line of /events is a snapshot of all presets. The stream stays open, so curl
        # always times out.
        machine.wait_until_succeeds(
            f"(curl -sN --max-time 2 127.0.0.1:8100/events || true) | head -n1 | grep -q '\"status\":\"{status}\"'",
            timeout=30,
        )

    machine.wait_for_unit("kanata-tray.service")
    wait_for_status("running")

    # kanata runs as the daemon's dynamic user, not root
    machine.succeed("test \"$(ps -o user= -C kanata)\" != root")

    machine.succeed("curl -sf 127.0.0.1:8100/stop_all")
    wait_for_status("idle")
    machine.succeed("curl -sf 127.0.0.1:8100/start_all_default")
    machine.wait_until_succeeds("pgrep -x kanata", timeout=30)

    machine.systemctl("stop kanata-tray.service")
    machine.fail("pgrep -x kanata")
    # the daemon stopped kanata itself, before systemd had to kill it
    machine.fail("journalctl -u kanata-tray.service | grep -q SIGKILL")

    machine.succeed("test -e /etc/systemd/user/kanata-tray-ui.service")
  '';
}
