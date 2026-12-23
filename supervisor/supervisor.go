package supervisor

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"time"

	"github.com/k0kubun/pp/v3"
	"github.com/labstack/gommon/log"

	"github.com/rszyma/kanata-tray/config"
	runner_pkg "github.com/rszyma/kanata-tray/runner"
)

type PresetInfo struct {
	Name    string       `json:"name"`
	Status  KanataStatus `json:"status"`
	Autorun bool         `json:"autorun"`
	Layer   string       `json:"layer,omitempty"`
}

// Exactly one field is set.
type Event struct {
	StatusChange   *StatusChangeEvent   `json:"status_change,omitempty"`
	LayerChange    *LayerChangeEvent    `json:"layer_change,omitempty"`
	LayerNames     *LayerNamesEvent     `json:"layer_names,omitempty"`
	ConfigReloaded *ConfigReloadedEvent `json:"config_reloaded,omitempty"`
}

type StatusChangeEvent struct {
	Preset string       `json:"preset"`
	Status KanataStatus `json:"status"`
}

type LayerChangeEvent struct {
	Preset string `json:"preset"`
	Layer  string `json:"layer"`
}

type LayerNamesEvent struct {
	Preset string   `json:"preset"`
	Names  []string `json:"names"`
}

type ConfigReloadedEvent struct {
	Preset string `json:"preset"`
}

const subscriberBuffer = 256

type Supervisor struct {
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

	subscribers map[chan Event]struct{}
	cmdCh       chan func()
}

func NewSupervisor(presets []Preset, allowConcurrentPresets bool) *Supervisor {
	n := len(presets)
	statuses := make([]KanataStatus, n)
	for i := range statuses {
		statuses[i] = StatusIdle
	}
	return &Supervisor{
		runner:                   runner_pkg.NewRunner(),
		concurrentPresets:        allowConcurrentPresets,
		scheduledPresetIndex:     -1,
		presets:                  presets,
		statuses:                 statuses,
		activeLayers:             make([]string, n),
		presetCancelFuncs:        make([]context.CancelFunc, n),
		presetAutorestartLimiter: make([]RestartLimiter, n),
		presetLogFiles:           make([]*os.File, n),
		subscribers:              make(map[chan Event]struct{}),
		cmdCh:                    make(chan func()),
	}
}

func NewSupervisorFromConfig(cfg config.Config) (*Supervisor, error) {
	presets, err := PresetsFromConfig(cfg)
	if err != nil {
		return nil, fmt.Errorf("failed to load presets from config: %v", err)
	}
	return NewSupervisor(presets, cfg.General.AllowConcurrentPresets), nil
}

// Runs fn on the Run() goroutine and waits for it to finish. Preset state is
// only accessed from that goroutine, so commands are serialized with kanata events and exits.
// Must not be called from that goroutine itself (including inside fn), or it deadlocks.
func (s *Supervisor) do(fn func()) {
	done := make(chan struct{})
	s.cmdCh <- func() {
		fn()
		close(done)
	}
	<-done
}

func (s *Supervisor) runPreset(presetIndex int) {
	if s.shuttingDown {
		return
	}
	if !s.concurrentPresets && s.isAnyPresetRunning() {
		log.Infof("Switching preset to '%s'", s.presets[presetIndex].Name)
		for i := range s.presets {
			s.cancel(i)
			s.setStatus(i, StatusIdle)
		}
		if s.scheduledPresetIndex != -1 {
			log.Warnf("the previously scheduled preset was not ran!")
		}
		s.scheduledPresetIndex = presetIndex
		// Preset has been scheduled to run, and will actutally be run when the previous one exits.
		return
	}

	preset := s.presets[presetIndex]
	log.Infof("Running preset '%s'", preset.Name)
	s.setStatus(presetIndex, StatusStarting)

	s.presetLogFiles[presetIndex].Close()
	var err error
	s.presetLogFiles[presetIndex], err = os.CreateTemp("", "kanata_lastrun_*.log")
	if err != nil {
		log.Errorf("failed to create temp log file: %v", err)
		s.setStatus(presetIndex, StatusCrashed)
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	err = s.runner.Run(
		ctx,
		preset.Name,
		preset.Config.KanataExecutable,
		preset.Config.KanataConfig,
		preset.Config.TcpPort,
		preset.Config.Hooks,
		preset.Config.ExtraArgs,
		preset.Config.ExtraEnv,
		s.presetLogFiles[presetIndex],
	)
	if err != nil {
		log.Errorf("runner.Run failed with: %v", err)
		s.setStatus(presetIndex, StatusCrashed)
		cancel()
		return
	}
	s.cancel(presetIndex)
	s.setStatus(presetIndex, StatusRunning)
	s.presetCancelFuncs[presetIndex] = cancel
}

func (s *Supervisor) Run() {
	serverMessageCh := s.runner.ServerMessageCh()
	retCh := s.runner.RetCh()

	for {
		select {
		case fn := <-s.cmdCh:
			fn()
		case event := <-serverMessageCh:
			if log.Level() <= log.DEBUG {
				log.Debugf("Received an event from kanata (preset=%s): %v, ", event.PresetName, pp.Sprint(event.Item))
			}
			i, err := s.indexFromPresetName(event.PresetName)
			if err != nil {
				continue
			}
			if event.Item.LayerChange != nil {
				s.activeLayers[i] = event.Item.LayerChange.NewLayer
				s.emit(Event{LayerChange: &LayerChangeEvent{Preset: event.PresetName, Layer: s.activeLayers[i]}})
			}
			if event.Item.LayerNames != nil {
				s.emit(Event{LayerNames: &LayerNamesEvent{Preset: event.PresetName, Names: event.Item.LayerNames.Names}})
			}
			if event.Item.ConfigFileReload != nil {
				s.emit(Event{ConfigReloaded: &ConfigReloadedEvent{Preset: event.PresetName}})
			}
		case ret := <-retCh:
			s.handlePresetExit(ret.PresetName, ret.Item)
		}
	}
}

func (s *Supervisor) handlePresetExit(presetName string, runnerPipelineErr error) {
	i, err := s.indexFromPresetName(presetName)
	if err != nil {
		log.Error(err)
		return
	}

	s.cancel(i) // this may be noop; just making sure all it's cleaned up.

	if !(runnerPipelineErr == nil || errors.Is(runnerPipelineErr, context.Canceled)) {
		kanataLogInfoSuffix := ""
		if errors.Is(runnerPipelineErr, runner_pkg.KanataCommandFailed) {
			kanataLogsFile := "<log file unavailable>"
			if f := s.presetLogFiles[i]; f != nil {
				kanataLogsFile = f.Name()
			}
			kanataLogInfoSuffix = fmt.Sprintf("; see kanata logs at %s", kanataLogsFile)
		}
		log.Errorf("Kanata runner terminated with an error: %v%s", runnerPipelineErr, kanataLogInfoSuffix)
		s.setStatus(i, StatusCrashed)

		// exclude PostStopHookFailed from autorestart-on-crash, to not fall into a restart loop.
		if s.presets[i].Config.AutorestartOnCrash && !errors.Is(runnerPipelineErr, runner_pkg.PostStopHookFailed) {
			attemptCount, isAllowed := s.presetAutorestartLimiter[i].BeginAttempt()
			if isAllowed {
				log.Infof("[autorestart-on-crash] Restarting [%d/%d]", attemptCount, AutorestartLimit)
				s.runPreset(i)
			} else {
				log.Warnf("[autorestart-on-crash] Restarts have been triggering too rapidly. Stopping futher attempts.")
				s.presetAutorestartLimiter[i].Clear()
			}
		}
	} else {
		log.Infof("Previous kanata process terminated successfully")
		s.setStatus(i, StatusIdle)
	}
	if s.scheduledPresetIndex != -1 {
		scheduled := s.scheduledPresetIndex
		s.scheduledPresetIndex = -1
		s.runPreset(scheduled)
	}
}

func (s *Supervisor) start(i int) {
	switch s.statuses[i] {
	case StatusIdle:
		s.runPreset(i)
	case StatusCrashed:
		s.presetAutorestartLimiter[i].Clear()
		s.runPreset(i)
	case StatusRunning, StatusStarting:
	}
}

func (s *Supervisor) stop(i int) {
	switch s.statuses[i] {
	case StatusRunning, StatusStarting:
		s.cancel(i)
	case StatusIdle, StatusCrashed:
	}
}

// Run all presets with autorun=true. NOOP if they are running already.
func (s *Supervisor) autorun() {
	autoranOnePreset := false
	for i, preset := range s.presets {
		if preset.Config.Autorun {
			if !s.concurrentPresets {
				if !autoranOnePreset {
					autoranOnePreset = true
				} else {
					log.Warnf("more than 1 preset has autorun enabled, but " +
						"can't run them all, because `allow_concurrent_presets` is not enabled.")
					break
				}
			}
			s.start(i)
		}
	}
}

// Stops all presets and waits for them to exit, up to timeout. Presets can't be started afterwards.
func (s *Supervisor) Shutdown(timeout time.Duration) {
	deadline := time.Now().Add(timeout)
	var lastLog time.Time
	for time.Now().Before(deadline) {
		var running []string
		s.do(func() {
			s.shuttingDown = true
			s.scheduledPresetIndex = -1
			for i, p := range s.presets {
				switch s.statuses[i] {
				case StatusRunning, StatusStarting:
					running = append(running, p.Name)
					s.cancel(i)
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

func (s *Supervisor) indexFromPresetName(presetName string) (int, error) {
	for i, p := range s.presets {
		if p.Name == presetName {
			return i, nil
		}
	}
	return 0, fmt.Errorf("preset '%s' doesn't exist", presetName)
}

func (s *Supervisor) isAnyPresetRunning() bool {
	return slices.Contains(s.statuses, StatusRunning)
}

func (s *Supervisor) setStatus(presetIndex int, status KanataStatus) {
	s.statuses[presetIndex] = status
	if status != StatusRunning {
		s.activeLayers[presetIndex] = ""
	}
	s.emit(Event{StatusChange: &StatusChangeEvent{Preset: s.presets[presetIndex].Name, Status: status}})
}

// A subscriber that can't keep up is dropped: its channel is closed, and it can subscribe again.
func (s *Supervisor) emit(ev Event) {
	for ch := range s.subscribers {
		select {
		case ch <- ev:
		default:
			log.Warnf("dropping a subscriber that doesn't keep up with events")
			close(ch)
			delete(s.subscribers, ch)
		}
	}
}

// Cancels (stops) preset at given index, releasing immediately (non-blocking).
func (s *Supervisor) cancel(presetIndex int) {
	cancel := s.presetCancelFuncs[presetIndex]
	if cancel != nil {
		cancel()
	}
	s.presetCancelFuncs[presetIndex] = nil
}
