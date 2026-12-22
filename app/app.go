package app

import (
	"bytes"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"syscall"
	"time"

	"github.com/getlantern/systray"
	"github.com/labstack/gommon/log"
	"github.com/skratchdot/open-golang/open"

	"github.com/rszyma/kanata-tray/status_icons"
	"github.com/rszyma/kanata-tray/supervisor"
)

type Settings struct {
	LayerIcons   LayerIcons
	LogFilepath  string
	ConfigFolder string
}

type SystrayApp struct {
	backend  Backend
	settings Settings

	presetNames  []string
	statuses     []supervisor.KanataStatus
	activeLayers []string // top of kanata's layer stack; "" if not running
	currentIcon  status_icons.Icon
	// Index of the preset with the most recent layer change; -1 if none.
	// Its layer icon is shown when several presets are running.
	lastLayerPreset int

	// Menu items

	mPresets        []*systray.MenuItem
	mPresetLogs     []*systray.MenuItem
	mPresetStatuses []*systray.MenuItem

	mOptions  *systray.MenuItem
	mShowLogs *systray.MenuItem
	mQuit     *systray.MenuItem
}

func NewSystrayApp(backend Backend, settings Settings) *SystrayApp {
	return &SystrayApp{
		backend:         backend,
		settings:        settings,
		lastLayerPreset: -1,
	}
}

// Builds the menu from the snapshot and keeps it updated from the events.
// Call from systray's onReady.
func (a *SystrayApp) Start(snapshot []supervisor.PresetInfo, events <-chan supervisor.Event, unsubscribe func()) {
	a.setIcon(status_icons.Default)
	systray.SetTooltip("kanata-tray")

	for _, p := range snapshot {
		menuItem := systray.AddMenuItem(presetTitle(p.Name, supervisor.StatusIdle), "Switch to preset: "+p.Name)
		a.mPresets = append(a.mPresets, menuItem)

		statusItem := menuItem.AddSubMenuItem(statusText(supervisor.StatusIdle), "kanata status for this preset")
		a.mPresetStatuses = append(a.mPresetStatuses, statusItem)
		a.presetNames = append(a.presetNames, p.Name)
		a.statuses = append(a.statuses, supervisor.StatusIdle)
		a.activeLayers = append(a.activeLayers, "")

		openLogsItem := menuItem.AddSubMenuItem("Open kanata logs", "Open kanata log file")
		a.mPresetLogs = append(a.mPresetLogs, openLogsItem)
	}

	systray.AddSeparator()

	a.mOptions = systray.AddMenuItem("Configure", "Reveals kanata-tray config file")
	a.mShowLogs = systray.AddMenuItem("Open logs", "Reveals kanata-tray log file")
	a.mQuit = systray.AddMenuItem("Exit tray", "")

	go a.handleClicks()
	go a.followEvents(snapshot, events, unsubscribe)
}

func (a *SystrayApp) followEvents(snapshot []supervisor.PresetInfo, events <-chan supervisor.Event, unsubscribe func()) {
	for {
		a.applySnapshot(snapshot)
		for ev := range events {
			a.handleEvent(ev)
		}
		unsubscribe()
		log.Warnf("lost the connection to the daemon, reconnecting")
		a.setDisconnected(true)
		snapshot, events, unsubscribe = SubscribeRetrying(a.backend)
		a.setDisconnected(false)
		if !slices.Equal(names(snapshot), a.presetNames) {
			log.Infof("presets changed, restarting the tray")
			restartSelf()
			return
		}
	}
}

// Retries until the backend accepts the subscription, e.g. until the daemon is reachable.
func SubscribeRetrying(backend Backend) ([]supervisor.PresetInfo, <-chan supervisor.Event, func()) {
	for i := 0; ; i++ {
		snapshot, events, unsubscribe, err := backend.Subscribe()
		if err == nil {
			return snapshot, events, unsubscribe
		}
		if i == 0 {
			log.Infof("can't reach the daemon, retrying every 2s: %v", err)
		} else {
			log.Debugf("subscribe failed: %v", err)
		}
		time.Sleep(2 * time.Second)
	}
}

func (a *SystrayApp) setDisconnected(disconnected bool) {
	for _, item := range a.mPresets {
		if disconnected {
			item.Disable()
		} else {
			item.Enable()
		}
	}
	if disconnected {
		systray.SetTooltip("kanata-tray (daemon unreachable)")
		a.setIcon(status_icons.Pause)
	} else {
		systray.SetTooltip("kanata-tray")
	}
}

func (a *SystrayApp) applySnapshot(snapshot []supervisor.PresetInfo) {
	for _, p := range snapshot {
		a.setStatus(p.Name, p.Status)
		if p.Layer != "" {
			a.setLayer(p.Name, p.Layer)
		}
	}
}

func (a *SystrayApp) handleEvent(ev supervisor.Event) {
	switch {
	case ev.StatusChange != nil:
		a.setStatus(ev.StatusChange.Preset, ev.StatusChange.Status)
	case ev.LayerChange != nil:
		a.setLayer(ev.LayerChange.Preset, ev.LayerChange.Layer)
	case ev.LayerNames != nil:
		for _, mappedLayerName := range a.settings.LayerIcons.MappedLayers(ev.LayerNames.Preset) {
			if !slices.Contains(ev.LayerNames.Names, mappedLayerName) {
				log.Warnf("Layer '%s' is mapped to an icon, but doesn't exist in the loaded kanata config", mappedLayerName)
			}
		}
	case ev.ConfigReloaded != nil:
		prevIcon := a.currentIcon
		a.setIcon(status_icons.LiveReload)
		time.Sleep(150 * time.Millisecond)
		a.setIcon(prevIcon)
	}
}

func (a *SystrayApp) handleClicks() {
	toggleCh := multipleMenuItemsClickListener(a.mPresetStatuses)
	openLogsCh := multipleMenuItemsClickListener(a.mPresetLogs)
	for {
		select {
		// The backend can be remote, so its calls don't block the other menu items.
		case i := <-toggleCh:
			go func() {
				if _, err := a.backend.TogglePreset(a.presetNames[i]); err != nil {
					log.Errorf("toggling preset '%s' failed: %v", a.presetNames[i], err)
				}
			}()
		case i := <-openLogsCh:
			go func() {
				presetName := a.presetNames[i]
				filename, err := a.backend.KanataLogFile(presetName)
				if err != nil {
					log.Warnf("No log file for preset '%s': %v", presetName, err)
					return
				}
				log.Debugf("Opening log file for preset '%s': '%s'", presetName, filename)
				open.Start(filename)
			}()
		case <-a.mOptions.ClickedCh:
			open.Start(a.settings.ConfigFolder)
		case <-a.mShowLogs.ClickedCh:
			open.Start(a.settings.LogFilepath)
		case <-a.mQuit.ClickedCh:
			log.Info("Clicked \"Exit tray button\", exiting.")
			systray.Quit()
		}
	}
}

func (a *SystrayApp) setStatus(presetName string, status supervisor.KanataStatus) {
	presetIndex := slices.Index(a.presetNames, presetName)
	if presetIndex < 0 {
		log.Warnf("status update for unknown preset '%s'", presetName)
		return
	}
	a.statuses[presetIndex] = status
	a.mPresetStatuses[presetIndex].SetTitle(statusText(status))
	a.mPresets[presetIndex].SetTitle(presetTitle(presetName, status))
	if status != supervisor.StatusRunning {
		a.activeLayers[presetIndex] = ""
	}
	if status == supervisor.StatusCrashed {
		a.setIcon(status_icons.Crash)
		return
	}
	a.refreshIcon()
}

func (a *SystrayApp) setLayer(presetName, layerName string) {
	i := slices.Index(a.presetNames, presetName)
	if i < 0 {
		log.Warnf("layer update for unknown preset '%s'", presetName)
		return
	}
	a.activeLayers[i] = layerName
	a.lastLayerPreset = i
	a.refreshIcon()
}

func (a *SystrayApp) refreshIcon() {
	running := a.lastLayerPreset
	if running == -1 || a.statuses[running] != supervisor.StatusRunning {
		running = slices.Index(a.statuses, supervisor.StatusRunning)
	}
	if running != -1 {
		a.setIcon(a.layerIcon(a.presetNames[running], a.activeLayers[running]))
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

func statusText(status supervisor.KanataStatus) string {
	switch status {
	case supervisor.StatusStarting:
		return "Kanata Status: Starting..."
	case supervisor.StatusRunning:
		return "Kanata Status: Running (click to stop)"
	case supervisor.StatusCrashed:
		return "Kanata Status: Crashed (click to restart)"
	case supervisor.StatusIdle:
		return "Kanata Status: Not Running (click to run)"
	}
	return "Kanata Status: Unknown"
}

func presetTitle(presetName string, status supervisor.KanataStatus) string {
	switch status {
	case supervisor.StatusRunning:
		return "> Preset: " + presetName
	case supervisor.StatusCrashed:
		return "[ERR] Preset: " + presetName
	}
	return "Preset: " + presetName
}

// setIcon updates the tray icon. Template icons are set as macOS template
// images (tinted from their alpha channel to match a light/dark menu bar);
// on other platforms they are used as-is.
func (a *SystrayApp) setIcon(icon status_icons.Icon) {
	if len(icon.Data) == 0 {
		log.Errorf("refusing to set an empty tray icon")
		return
	}
	// Skip identical icons. Each set is costly even with the same bytes: on
	// Linux systray writes a new temp file and the tray host reloads it.
	if icon.IsTemplate == a.currentIcon.IsTemplate && bytes.Equal(icon.Data, a.currentIcon.Data) {
		return
	}
	a.currentIcon = icon
	if icon.IsTemplate {
		systray.SetTemplateIcon(icon.Data, icon.Data)
	} else {
		systray.SetIcon(icon.Data)
	}
}

func names(snapshot []supervisor.PresetInfo) []string {
	var res []string
	for _, p := range snapshot {
		res = append(res, p.Name)
	}
	return res
}

// Set for a process started by restartSelf, so it appends to the log instead of truncating it.
const RestartedEnv = "KANATA_TRAY_RESTARTED"

// getlantern/systray can't remove menu items, only hide them, and new ones are appended after
// "Exit tray". So a changed preset list restarts the process to build the menu from scratch.
// Returns only when the tray is quitting.
func restartSelf() {
	exe, err := os.Executable()
	if err != nil {
		log.Errorf("os.Executable: %v", err)
		systray.Quit()
		return
	}
	env := append(os.Environ(), RestartedEnv+"=1")
	// On macOS the exec'd tray reaches onReady, but its status item never shows up, so
	// start a new process there instead.
	if runtime.GOOS != "darwin" {
		err = syscall.Exec(exe, os.Args, env)
		// Always the case on Windows, which has no exec.
		log.Debugf("exec failed (%v), starting a new process instead", err)
	}
	cmd := exec.Command(exe, os.Args[1:]...)
	cmd.Env = env
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		log.Errorf("restarting kanata-tray failed: %v", err)
	}
	// Not os.Exit: on Windows that leaves a stale icon until the mouse passes over it.
	systray.Quit()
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
