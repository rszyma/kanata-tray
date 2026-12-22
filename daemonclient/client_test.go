//go:build !windows

package daemonclient

import (
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rszyma/kanata-tray/config"
	"github.com/rszyma/kanata-tray/controlserver"
	"github.com/rszyma/kanata-tray/supervisor"
)

func waitFor(t *testing.T, events <-chan supervisor.Event, what string, match func(supervisor.Event) bool) {
	t.Helper()
	timeout := time.After(8 * time.Second)
	for {
		select {
		case ev, ok := <-events:
			if !ok {
				t.Fatalf("event stream closed while waiting for %s", what)
			}
			if match(ev) {
				return
			}
		case <-timeout:
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

func status(s supervisor.KanataStatus) func(supervisor.Event) bool {
	return func(ev supervisor.Event) bool { return ev.StatusChange != nil && ev.StatusChange.Status == s }
}

func TestDaemonAndClient(t *testing.T) {
	for _, network := range []string{"tcp", "unix"} {
		t.Run(network, func(t *testing.T) { testDaemonAndClient(t, network) })
	}
}

func testDaemonAndClient(t *testing.T, network string) {
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	t.Setenv("HOME", dir)

	kanataLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer kanataLn.Close()
	go func() {
		conn, err := kanataLn.Accept()
		if err != nil {
			return
		}
		conn.Write([]byte(`{"LayerChange":{"new":"nav"}}` + "\n"))
	}()

	fakeKanata := filepath.Join(dir, "kanata")
	if err := os.WriteFile(fakeKanata, []byte("#!/bin/sh\necho fake kanata\nexec sleep 1000\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	s := supervisor.NewSupervisor([]supervisor.Preset{{
		Name: "main: one",
		Config: config.Preset{
			KanataExecutable: fakeKanata,
			TcpPort:          kanataLn.Addr().(*net.TCPAddr).Port,
		},
	}}, false)
	go s.Run()
	defer s.Shutdown(5 * time.Second)

	addr := "127.0.0.1:0"
	if network == "unix" {
		addr = filepath.Join(dir, "control.sock")
	}
	ln, err := net.Listen(network, addr)
	if err != nil {
		t.Fatal(err)
	}
	go controlserver.Serve(s, ln)

	c := NewClient(ln.Addr().String())
	snapshot, events, unsubscribe, err := c.Subscribe()
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot) != 1 || snapshot[0].Name != "main: one" || snapshot[0].Status != supervisor.StatusIdle {
		t.Fatalf("snapshot: %+v", snapshot)
	}

	if msg, err := c.TogglePreset("main: one"); err != nil || msg != "started" {
		t.Fatalf("toggle: %q, %v", msg, err)
	}
	waitFor(t, events, "running", status(supervisor.StatusRunning))
	waitFor(t, events, "layer change", func(ev supervisor.Event) bool {
		return ev.LayerChange != nil && ev.LayerChange.Preset == "main: one" && ev.LayerChange.Layer == "nav"
	})

	if _, err := c.TogglePreset("nonexistent"); err == nil {
		t.Errorf("toggling a nonexistent preset must fail")
	}

	if msg, err := c.TogglePreset("main: one"); err != nil || msg != "stopped" {
		t.Fatalf("toggle: %q, %v", msg, err)
	}
	waitFor(t, events, "idle", status(supervisor.StatusIdle))

	unsubscribe()
	for range events {
	}
}
