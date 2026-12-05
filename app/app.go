package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"time"

	"github.com/getlantern/systray"
	"github.com/k0kubun/pp/v3"
	"github.com/labstack/gommon/log"
	"github.com/skratchdot/open-golang/open"

	runner_pkg "github.com/rszyma/kanata-tray/runner"
	"github.com/rszyma/kanata-tray/status_icons"
)

type Settings struct {
	LayerIcons   LayerIcons
	LogFilepath  string
	ConfigFolder string
}

type SystrayApp struct {
	settings Settings

	runner            *runner_pkg.Runner
	concurrentPresets bool

	// Used when `concurrentPresets` is disabled and switching from another running preset.
	// Value -1 denotes that no config is scheduled to run.
	scheduledPresetIndex int
	shuttingDown         bool

	presets                  []Preset
	statuses                 []KanataStatus
	activeLayers             []string             // top of kanata's layer stack; "" if not running
	presetCancelFuncs        []context.CancelFunc // cancel functions can be nil
	presetAutorestartLimiter []RestartLimiter
	presetLogFiles           []*os.File

	currentIcon status_icons.Icon
	// Index of the preset with the most recent layer change; -1 if none.
	// Its layer icon is shown when several presets are running.
	lastLayerPreset int

	cmdCh            chan func()
	togglePresetCh   chan int // the value sent in channel is an index of preset
	openPresetLogsCh chan int // the value sent in channel is an index of preset

	// Menu items

	mPresets        []*systray.MenuItem
	mPresetLogs     []*systray.MenuItem
	mPresetStatuses []*systray.MenuItem

	mOptions  *systray.MenuItem
	mShowLogs *systray.MenuItem
	mQuit     *systray.MenuItem
}

type Opts struct {
	Presets                []Preset
	AllowConcurrentPresets bool
}

func NewSystrayApp(opts Opts, settings Settings) *SystrayApp {
	return &SystrayApp{
		settings:             settings,
		presets:              opts.Presets,
		scheduledPresetIndex: -1,
		lastLayerPreset:      -1,
		concurrentPresets:    opts.AllowConcurrentPresets,
		runner:               runner_pkg.NewRunner(),
		cmdCh:                make(chan func()),
	}
}

func (a *SystrayApp) InitSystray() *SystrayApp {
	if a == nil || a.scheduledPresetIndex != -1 {
		panic("InitSystray must be called on a freshly created instance")
	}

	a.setIcon(status_icons.Default)
	systray.SetTooltip("kanata-tray")

	for _, p := range a.presets {
		menuItem := systray.AddMenuItem(presetTitle(p.Name, StatusIdle), "Switch to preset: "+p.Name)
		a.mPresets = append(a.mPresets, menuItem)

		statusItem := menuItem.AddSubMenuItem(statusText(StatusIdle), "kanata status for this preset")
		a.mPresetStatuses = append(a.mPresetStatuses, statusItem)
		a.statuses = append(a.statuses, StatusIdle)
		a.activeLayers = append(a.activeLayers, "")

		a.presetCancelFuncs = append(a.presetCancelFuncs, nil)

		openLogsItem := menuItem.AddSubMenuItem("Open kanata logs", "Open kanata log file")
		a.mPresetLogs = append(a.mPresetLogs, openLogsItem)

		a.presetAutorestartLimiter = append(a.presetAutorestartLimiter, RestartLimiter{})

		a.presetLogFiles = append(a.presetLogFiles, nil)
	}

	systray.AddSeparator()

	a.mOptions = systray.AddMenuItem("Configure", "Reveals kanata-tray config file")
	a.mShowLogs = systray.AddMenuItem("Open logs", "Reveals kanata-tray log file")
	a.mQuit = systray.AddMenuItem("Exit tray", "Closes kanata (if running) and exits the tray")

	a.togglePresetCh = multipleMenuItemsClickListener(a.mPresetStatuses)
	a.openPresetLogsCh = multipleMenuItemsClickListener(a.mPresetLogs)

	return a
}

// Runs fn on the StartProcessingLoop() goroutine and waits for it to finish. Preset state is
// only accessed from that goroutine, so commands are serialized with kanata events and exits.
// Must not be called from that goroutine itself (including inside fn), or it deadlocks.
func (a *SystrayApp) do(fn func()) {
	done := make(chan struct{})
	a.cmdCh <- func() {
		fn()
		close(done)
	}
	<-done
}

func (a *SystrayApp) runPreset(presetIndex int) {
	if a.shuttingDown {
		return
	}
	if !a.concurrentPresets && a.isAnyPresetRunning() {
		log.Infof("Switching preset to '%s'", a.presets[presetIndex].Name)
		for i := range a.presets {
			a.cancel(i)
			a.setStatus(i, StatusIdle)
		}
		if a.scheduledPresetIndex != -1 {
			log.Warnf("the previously scheduled preset was not ran!")
		}
		a.scheduledPresetIndex = presetIndex
		// Preset has been scheduled to run, and will actutally be run when the previous one exits.
		return
	}

	preset := a.presets[presetIndex]
	log.Infof("Running preset '%s'", preset.Name)
	a.setStatus(presetIndex, StatusStarting)

	a.presetLogFiles[presetIndex].Close()
	var err error
	a.presetLogFiles[presetIndex], err = os.CreateTemp("", "kanata_lastrun_*.log")
	if err != nil {
		log.Errorf("failed to create temp log file: %v", err)
		a.setStatus(presetIndex, StatusCrashed)
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	err = a.runner.Run(
		ctx,
		preset.Name,
		preset.Config.KanataExecutable,
		preset.Config.KanataConfig,
		preset.Config.TcpPort,
		preset.Config.Hooks,
		preset.Config.ExtraArgs,
		preset.Config.ExtraEnv,
		a.presetLogFiles[presetIndex],
	)
	if err != nil {
		log.Errorf("runner.Run failed with: %v", err)
		a.setStatus(presetIndex, StatusCrashed)
		cancel()
		return
	}
	a.cancel(presetIndex)
	a.setStatus(presetIndex, StatusRunning)
	a.presetCancelFuncs[presetIndex] = cancel
}

func (a *SystrayApp) StartProcessingLoop() {
	a.setIcon(status_icons.Pause)

	serverMessageCh := a.runner.ServerMessageCh()
	retCh := a.runner.RetCh()

	for {
		select {
		case fn := <-a.cmdCh:
			fn()
		case event := <-serverMessageCh:
			log.Debugf("Received an event from kanata (preset=%s): %v, ", event.PresetName, pp.Sprint(event.Item))

			if event.Item.LayerChange != nil {
				if i, err := a.indexFromPresetName(event.PresetName); err == nil {
					a.activeLayers[i] = event.Item.LayerChange.NewLayer
					a.lastLayerPreset = i
					a.refreshIcon()
				}
			}
			if event.Item.LayerNames != nil {
				mappedLayers := a.settings.LayerIcons.MappedLayers(event.PresetName)
				for _, mappedLayerName := range mappedLayers {
					found := slices.Contains(event.Item.LayerNames.Names, mappedLayerName)
					if !found {
						log.Warnf("Layer '%s' is mapped to an icon, but doesn't exist in the loaded kanata config", mappedLayerName)
					}
				}
			}
			if event.Item.ConfigFileReload != nil {
				prevIcon := a.currentIcon
				a.setIcon(status_icons.LiveReload)
				time.Sleep(150 * time.Millisecond)
				a.setIcon(prevIcon)
			}
		case ret := <-retCh:
			a.handlePresetExit(ret.PresetName, ret.Item)
		case i := <-a.togglePresetCh:
			switch a.statuses[i] {
			case StatusRunning, StatusStarting:
				a.stop(i)
			case StatusIdle, StatusCrashed:
				a.start(i)
			}
		case i := <-a.openPresetLogsCh:
			presetName := a.presets[i].Name
			f := a.presetLogFiles[i]
			if f == nil {
				log.Warnf("No log file found for preset '%s'", presetName)
			} else {
				filename := f.Name()
				log.Debugf("Opening log file for preset '%s': '%s'", presetName, filename)
				open.Start(filename)
			}
		case <-a.mOptions.ClickedCh:
			open.Start(a.settings.ConfigFolder)
		case <-a.mShowLogs.ClickedCh:
			open.Start(a.settings.LogFilepath)
		case <-a.mQuit.ClickedCh:
			log.Info("Clicked \"Exit tray button\", exiting.")
			go func() {
				a.Shutdown(6 * time.Second)
				os.Exit(1)
			}()
		}
	}
}

func (a *SystrayApp) handlePresetExit(presetName string, runnerPipelineErr error) {
	i, err := a.indexFromPresetName(presetName)
	if err != nil {
		log.Error(err)
		return
	}

	a.cancel(i) // this may be noop; just making sure all it's cleaned up.

	if !(runnerPipelineErr == nil || errors.Is(runnerPipelineErr, context.Canceled)) {
		kanataLogInfoSuffix := ""
		if errors.Is(runnerPipelineErr, runner_pkg.KanataCommandFailed) {
			kanataLogsFile := "<log file unavailable>"
			if f := a.presetLogFiles[i]; f != nil {
				kanataLogsFile = f.Name()
			}
			kanataLogInfoSuffix = fmt.Sprintf("; see kanata logs at %s", kanataLogsFile)
		}
		log.Errorf("Kanata runner terminated with an error: %v%s", runnerPipelineErr, kanataLogInfoSuffix)
		a.setStatus(i, StatusCrashed)

		// exclude PostStopHookFailed from autorestart-on-crash, to not fall into a restart loop.
		if a.presets[i].Config.AutorestartOnCrash && !errors.Is(runnerPipelineErr, runner_pkg.PostStopHookFailed) {
			attemptCount, isAllowed := a.presetAutorestartLimiter[i].BeginAttempt()
			if isAllowed {
				log.Infof("[autorestart-on-crash] Restarting [%d/%d]", attemptCount, AutorestartLimit)
				a.runPreset(i)
			} else {
				log.Warnf("[autorestart-on-crash] Restarts have been triggering too rapidly. Stopping futher attempts.")
				a.presetAutorestartLimiter[i].Clear()
			}
		}
	} else {
		log.Infof("Previous kanata process terminated successfully")
		a.setStatus(i, StatusIdle)
	}
	if a.scheduledPresetIndex != -1 {
		scheduled := a.scheduledPresetIndex
		a.scheduledPresetIndex = -1
		a.runPreset(scheduled)
	}
}

func (a *SystrayApp) start(i int) {
	switch a.statuses[i] {
	case StatusIdle:
		a.runPreset(i)
	case StatusCrashed:
		a.presetAutorestartLimiter[i].Clear()
		a.runPreset(i)
	case StatusRunning, StatusStarting:
	}
}

func (a *SystrayApp) stop(i int) {
	switch a.statuses[i] {
	case StatusRunning, StatusStarting:
		a.cancel(i)
	case StatusIdle, StatusCrashed:
	}
}

// Run all presets with autorun=true. NOOP if they are running already.
func (a *SystrayApp) autorun() {
	autoranOnePreset := false
	for i, preset := range a.presets {
		if preset.Config.Autorun {
			if !a.concurrentPresets {
				if !autoranOnePreset {
					autoranOnePreset = true
				} else {
					log.Warnf("more than 1 preset has autorun enabled, but " +
						"can't run them all, because `allow_concurrent_presets` is not enabled.")
					break
				}
			}
			a.start(i)
		}
	}
}

// Stops all presets and waits for them to exit, up to timeout. Presets can't be started afterwards.
func (a *SystrayApp) Shutdown(timeout time.Duration) {
	deadline := time.Now().Add(timeout)
	var lastLog time.Time
	for time.Now().Before(deadline) {
		var running []string
		a.do(func() {
			a.shuttingDown = true
			a.scheduledPresetIndex = -1
			for i, p := range a.presets {
				switch a.statuses[i] {
				case StatusRunning, StatusStarting:
					running = append(running, p.Name)
					a.cancel(i)
				case StatusIdle, StatusCrashed:
				}
			}
		})
		if len(running) == 0 {
			return
		}
		if lastLog.IsZero() || time.Since(lastLog) >= time.Second {
			log.Debugf("waiting for presets to stop: %v", running)
			lastLog = time.Now()
		}
		time.Sleep(10 * time.Millisecond)
	}
	log.Warn("Cleanup deadline exceeded, releasing block")
}

func (a *SystrayApp) indexFromPresetName(presetName string) (int, error) {
	for i, p := range a.presets {
		if p.Name == presetName {
			return i, nil
		}
	}
	return 0, fmt.Errorf("preset '%s' doesn't exist", presetName)
}

func (a *SystrayApp) isAnyPresetRunning() bool {
	return slices.Contains(a.statuses, StatusRunning)
}

func (a *SystrayApp) setStatus(presetIndex int, status KanataStatus) {
	a.statuses[presetIndex] = status
	a.mPresetStatuses[presetIndex].SetTitle(statusText(status))
	a.mPresets[presetIndex].SetTitle(presetTitle(a.presets[presetIndex].Name, status))
	if status != StatusRunning {
		a.activeLayers[presetIndex] = ""
	}
	if status == StatusCrashed {
		a.setIcon(status_icons.Crash)
		return
	}
	a.refreshIcon()
}

func (a *SystrayApp) refreshIcon() {
	running := a.lastLayerPreset
	if running == -1 || a.statuses[running] != StatusRunning {
		running = slices.Index(a.statuses, StatusRunning)
	}
	if running != -1 {
		a.setIcon(a.layerIcon(a.presets[running].Name, a.activeLayers[running]))
	} else {
		a.setIcon(status_icons.Pause)
	}
}

func (a *SystrayApp) layerIcon(presetName, layerName string) status_icons.Icon {
	if layerName != "" {
		if icon := a.settings.LayerIcons.IconForLayerName(presetName, layerName); icon != nil {
			return *icon
		}
	}
	return status_icons.Default
}

func statusText(status KanataStatus) string {
	switch status {
	case StatusStarting:
		return "Kanata Status: Starting..."
	case StatusRunning:
		return "Kanata Status: Running (click to stop)"
	case StatusCrashed:
		return "Kanata Status: Crashed (click to restart)"
	case StatusIdle:
		return "Kanata Status: Not Running (click to run)"
	}
	return "Kanata Status: Unknown"
}

func presetTitle(presetName string, status KanataStatus) string {
	switch status {
	case StatusRunning:
		return "> Preset: " + presetName
	case StatusCrashed:
		return "[ERR] Preset: " + presetName
	}
	return "Preset: " + presetName
}

// Cancels (stops) preset at given index, releasing immediately (non-blocking).
func (a *SystrayApp) cancel(presetIndex int) {
	cancel := a.presetCancelFuncs[presetIndex]
	if cancel != nil {
		cancel()
	}
	a.presetCancelFuncs[presetIndex] = nil
}

// setIcon updates the tray icon. Template icons are set as macOS template
// images (tinted from their alpha channel to match a light/dark menu bar);
// on other platforms they are used as-is.
func (a *SystrayApp) setIcon(icon status_icons.Icon) {
	if len(icon.Data) == 0 {
		log.Errorf("refusing to set an empty tray icon")
		return
	}
	a.currentIcon = icon
	if icon.IsTemplate {
		systray.SetTemplateIcon(icon.Data, icon.Data)
	} else {
		systray.SetIcon(icon.Data)
	}
}

// Returns a channel that sends an index of item that was clicked.
// TODO: pass ctx and cleanup on ctx cancel.
func multipleMenuItemsClickListener(menuItems []*systray.MenuItem) chan int {
	ch := make(chan int)
	for i := range menuItems {
		i := i
		go func() {
			for range menuItems[i].ClickedCh {
				ch <- i
			}
		}()
	}
	return ch
}
