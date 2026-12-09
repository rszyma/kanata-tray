package app

import (
	"github.com/rszyma/kanata-tray/daemonclient"
	"github.com/rszyma/kanata-tray/supervisor"
)

// What the tray drives: the supervisor in-process, or a daemon over the control API.
// Stopping the supervisor is up to whoever created it, not the tray.
type Backend interface {
	Subscribe() (snapshot []supervisor.PresetInfo, events <-chan supervisor.Event, unsubscribe func(), err error)
	TogglePreset(presetName string) (string, error)
	KanataLogFile(presetName string) (string, error)
}

var _ Backend = (*daemonclient.Client)(nil)

type inProcessBackend struct{ *supervisor.Supervisor }

func InProcessBackend(s *supervisor.Supervisor) Backend {
	return inProcessBackend{s}
}

func (s inProcessBackend) Subscribe() ([]supervisor.PresetInfo, <-chan supervisor.Event, func(), error) {
	snapshot, events, unsubscribe := s.Supervisor.Subscribe()
	return snapshot, events, unsubscribe, nil
}
