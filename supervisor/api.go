package supervisor

import (
	"fmt"
)

func (s *Supervisor) StopPreset(presetName string) error {
	return s.doPreset(presetName, s.stop)
}

func (s *Supervisor) StopAllPresets() error {
	s.do(func() {
		for i := range s.presets {
			s.stop(i)
		}
	})
	return nil
}

func (s *Supervisor) StartPreset(presetName string) error {
	return s.doPreset(presetName, s.start)
}

func (s *Supervisor) StartAllDefaultPresets() error {
	s.do(s.autorun)
	return nil
}

func (s *Supervisor) TogglePreset(presetName string) (msg string, err error) {
	err = s.doPreset(presetName, func(i int) {
		switch s.statuses[i] {
		case StatusRunning, StatusStarting:
			s.stop(i)
			msg = "stopped"
		case StatusIdle, StatusCrashed:
			s.start(i)
			msg = "started"
		}
	})
	return msg, err
}

// If any default preset is running, stop them.
// If 0 default presets are running, start all default presets.
func (s *Supervisor) ToggleAllDefaultPresets() (msg string, err error) {
	s.do(func() {
		stoppedPresetsCount := 0
		for i, preset := range s.presets {
			status := s.statuses[i]
			if preset.Config.Autorun && (status == StatusRunning || status == StatusStarting) {
				s.stop(i)
				stoppedPresetsCount += 1
			}
		}
		if stoppedPresetsCount > 0 {
			msg = fmt.Sprintf("stopped %d presets", stoppedPresetsCount)
			return
		}
		s.autorun()
		msg = "started all default presets"
	})
	return msg, nil
}

// Events after the snapshot arrive on the channel. The channel is closed after unsubscribe.
func (s *Supervisor) Subscribe() (snapshot []PresetInfo, events <-chan Event, unsubscribe func()) {
	ch := make(chan Event, subscriberBuffer)
	s.do(func() {
		snapshot = s.snapshot()
		s.subscribers[ch] = struct{}{}
	})
	unsubscribe = func() {
		s.do(func() {
			if _, ok := s.subscribers[ch]; ok {
				close(ch)
				delete(s.subscribers, ch)
			}
		})
	}
	return snapshot, ch, unsubscribe
}

// Path of the log of the last kanata run of a preset.
func (s *Supervisor) KanataLogFile(presetName string) (string, error) {
	var path string
	err := s.doPreset(presetName, func(i int) {
		if f := s.presetLogFiles[i]; f != nil {
			path = f.Name()
		}
	})
	if err != nil {
		return "", err
	}
	if path == "" {
		return "", fmt.Errorf("preset '%s' hasn't run yet", presetName)
	}
	return path, nil
}

func (s *Supervisor) doPreset(presetName string, fn func(i int)) error {
	var err error
	s.do(func() {
		var i int
		i, err = s.indexFromPresetName(presetName)
		if err == nil {
			fn(i)
		}
	})
	return err
}

func (s *Supervisor) snapshot() []PresetInfo {
	snapshot := make([]PresetInfo, len(s.presets))
	for i, p := range s.presets {
		snapshot[i] = PresetInfo{
			Name:    p.Name,
			Status:  s.statuses[i],
			Autorun: p.Config.Autorun,
			Layer:   s.activeLayers[i],
		}
	}
	return snapshot
}
