package app

import (
	"fmt"
)

func (a *SystrayApp) StopPreset(presetName string) error {
	return a.doPreset(presetName, a.stop)
}

func (a *SystrayApp) StopAllPresets() error {
	a.do(func() {
		for i := range a.presets {
			a.stop(i)
		}
	})
	return nil
}

func (a *SystrayApp) StartPreset(presetName string) error {
	return a.doPreset(presetName, a.start)
}

func (a *SystrayApp) StartAllDefaultPresets() error {
	a.do(a.autorun)
	return nil
}

func (a *SystrayApp) TogglePreset(presetName string) (msg string, err error) {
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
func (a *SystrayApp) ToggleAllDefaultPresets() (msg string, err error) {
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

func (a *SystrayApp) doPreset(presetName string, fn func(i int)) error {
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
