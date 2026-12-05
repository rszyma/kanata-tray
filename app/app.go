package app

import (
	"slices"
	"time"

	"github.com/getlantern/systray"
	"github.com/labstack/gommon/log"
	"github.com/skratchdot/open-golang/open"

	"github.com/rszyma/kanata-tray/status_icons"
)

type Settings struct {
	LayerIcons   LayerIcons
	LogFilepath  string
	ConfigFolder string
}

type SystrayApp struct {
	sup      *Supervisor
	settings Settings

	presetNames  []string
	statuses     []KanataStatus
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

func NewSystrayApp(sup *Supervisor, settings Settings) *SystrayApp {
	return &SystrayApp{
		sup:             sup,
		settings:        settings,
		lastLayerPreset: -1,
	}
}

// Builds the menu from the supervisor's presets and keeps it updated from its events.
// Call from systray's onReady.
func (a *SystrayApp) Start() {
	snapshot, events, unsubscribe := a.sup.Subscribe()

	a.setIcon(status_icons.Default)
	systray.SetTooltip("kanata-tray")

	for _, p := range snapshot {
		menuItem := systray.AddMenuItem(presetTitle(p.Name, StatusIdle), "Switch to preset: "+p.Name)
		a.mPresets = append(a.mPresets, menuItem)

		statusItem := menuItem.AddSubMenuItem(statusText(StatusIdle), "kanata status for this preset")
		a.mPresetStatuses = append(a.mPresetStatuses, statusItem)
		a.presetNames = append(a.presetNames, p.Name)
		a.statuses = append(a.statuses, StatusIdle)
		a.activeLayers = append(a.activeLayers, "")

		openLogsItem := menuItem.AddSubMenuItem("Open kanata logs", "Open kanata log file")
		a.mPresetLogs = append(a.mPresetLogs, openLogsItem)
	}

	systray.AddSeparator()

	a.mOptions = systray.AddMenuItem("Configure", "Reveals kanata-tray config file")
	a.mShowLogs = systray.AddMenuItem("Open logs", "Reveals kanata-tray log file")
	a.mQuit = systray.AddMenuItem("Exit tray", "Closes kanata (if running) and exits the tray")

	go a.handleClicks()
	go a.followEvents(snapshot, events, unsubscribe)
}

func (a *SystrayApp) followEvents(snapshot []PresetInfo, events <-chan Event, unsubscribe func()) {
	for {
		a.applySnapshot(snapshot)
		for ev := range events {
			a.handleEvent(ev)
		}
		unsubscribe()
		log.Warnf("lost the event stream, resubscribing")
		snapshot, events, unsubscribe = a.sup.Subscribe()
	}
}

func (a *SystrayApp) applySnapshot(snapshot []PresetInfo) {
	for _, p := range snapshot {
		a.setStatus(p.Name, p.Status)
		if p.Layer != "" {
			a.setLayer(p.Name, p.Layer)
		}
	}
}

func (a *SystrayApp) handleEvent(ev Event) {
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
		case i := <-toggleCh:
			if _, err := a.sup.TogglePreset(a.presetNames[i]); err != nil {
				log.Errorf("toggling preset '%s' failed: %v", a.presetNames[i], err)
			}
		case i := <-openLogsCh:
			presetName := a.presetNames[i]
			filename, err := a.sup.KanataLogFile(presetName)
			if err != nil {
				log.Warnf("No log file for preset '%s': %v", presetName, err)
				continue
			}
			log.Debugf("Opening log file for preset '%s': '%s'", presetName, filename)
			open.Start(filename)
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

func (a *SystrayApp) setStatus(presetName string, status KanataStatus) {
	presetIndex := slices.Index(a.presetNames, presetName)
	if presetIndex < 0 {
		log.Warnf("status update for unknown preset '%s'", presetName)
		return
	}
	a.statuses[presetIndex] = status
	a.mPresetStatuses[presetIndex].SetTitle(statusText(status))
	a.mPresets[presetIndex].SetTitle(presetTitle(presetName, status))
	if status != StatusRunning {
		a.activeLayers[presetIndex] = ""
	}
	if status == StatusCrashed {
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
	if running == -1 || a.statuses[running] != StatusRunning {
		running = slices.Index(a.statuses, StatusRunning)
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
