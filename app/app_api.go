package app

import (
	"fmt"
)

func (a *Supervisor) StopPreset(presetName string) error {
	return a.doPreset(presetName, a.stop)
}

func (a *Supervisor) StopAllPresets() error {
	a.do(func() {
		for i := range a.presets {
			a.stop(i)
		}
	})
	return nil
}

func (a *Supervisor) StartPreset(presetName string) error {
	return a.doPreset(presetName, a.start)
}

func (a *Supervisor) StartAllDefaultPresets() error {
	a.do(a.autorun)
	return nil
}

func (a *Supervisor) TogglePreset(presetName string) (msg string, err error) {
	err = a.doPreset(presetName, func(i int) {
		switch a.statuses[i] {
		case StatusRunning, StatusStarting:
			a.stop(i)
			msg = "stopped"
		case StatusIdle, StatusCrashed:
			a.start(i)
			msg = "started"
		}
	})
	return msg, err
}

// If any default preset is running, stop them.
// If 0 default presets are running, start all default presets.
func (a *Supervisor) ToggleAllDefaultPresets() (msg string, err error) {
	a.do(func() {
		stoppedPresetsCount := 0
		for i, preset := range a.presets {
			status := a.statuses[i]
			if preset.Config.Autorun && (status == StatusRunning || status == StatusStarting) {
				a.stop(i)
				stoppedPresetsCount += 1
			}
		}
		if stoppedPresetsCount > 0 {
			msg = fmt.Sprintf("stopped %d presets", stoppedPresetsCount)
			return
		}
		a.autorun()
		msg = "started all default presets"
	})
	return msg, nil
}

// Events after the snapshot arrive on the channel. The channel is closed after unsubscribe.
func (a *Supervisor) Subscribe() (snapshot []PresetInfo, events <-chan Event, unsubscribe func()) {
	ch := make(chan Event, subscriberBuffer)
	a.do(func() {
		snapshot = make([]PresetInfo, len(a.presets))
		for i, p := range a.presets {
			snapshot[i] = PresetInfo{
				Name:    p.Name,
				Status:  a.statuses[i],
				Autorun: p.Config.Autorun,
				Layer:   a.activeLayers[i],
			}
		}
		a.subscribers[ch] = struct{}{}
	})
	unsubscribe = func() {
		a.do(func() {
			if _, ok := a.subscribers[ch]; ok {
				close(ch)
				delete(a.subscribers, ch)
			}
		})
	}
	return snapshot, ch, unsubscribe
}

// Path of the log of the last kanata run of a preset.
func (a *Supervisor) KanataLogFile(presetName string) (string, error) {
	var path string
	err := a.doPreset(presetName, func(i int) {
		if f := a.presetLogFiles[i]; f != nil {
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

func (a *Supervisor) doPreset(presetName string, fn func(i int)) error {
	var err error
	a.do(func() {
		var i int
		i, err = a.indexFromPresetName(presetName)
		if err == nil {
			fn(i)
		}
	})
	return err
}
