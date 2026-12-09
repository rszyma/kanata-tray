package main

import (
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"syscall"
	"time"

	"github.com/getlantern/systray"
	"github.com/kirsle/configdir"
	"github.com/labstack/gommon/log"
	"github.com/mattn/go-isatty"
	"github.com/spf13/pflag"

	app_pkg "github.com/rszyma/kanata-tray/app"
	"github.com/rszyma/kanata-tray/config"
	defaultconfig "github.com/rszyma/kanata-tray/config/default_config"
	"github.com/rszyma/kanata-tray/controlserver"
	"github.com/rszyma/kanata-tray/status_icons"
	"github.com/rszyma/kanata-tray/stripansi"
	"github.com/rszyma/kanata-tray/supervisor"
)

var (
	buildVersion string = "not_set"
	buildHash    string = "not_set"
	buildDate    string = "not_set"
)

var (
	logLevel = pflag.Uint("log-level", uint(log.INFO), "Set log level for kanata-tray (1-debug, 2-info, 3-warn) (NOTE: doesn't affect kanata logging level).")
	version  = pflag.Bool("version", false, "Print the version and exit.")
	help     = pflag.Bool("help", false, "Print help and exit.")
)

const (
	configFileName = "kanata-tray.toml"
	logFilename    = "kanata_tray_lastrun.log"
)

const additional_help = `
Environment Variables:
      KANATA_TRAY_CONFIG_DIR - sets custom config directory
      KANATA_TRAY_LOG_DIR - sets custom log directory (default is same folder as the binary)

`

func main() {
	pflag.Parse()

	if *help {
		fmt.Println("kanata-tray: tray icon for kanata")
		fmt.Println()
		fmt.Println("Options:")
		pflag.PrintDefaults()
		fmt.Print(additional_help)
		os.Exit(1)
	}

	if *version {
		fmt.Println("kanata-tray")
		fmt.Printf("Version: %s\n", buildVersion)
		fmt.Printf("Commit Hash: %s\n", buildHash)
		fmt.Printf("Build Date: %s\n", buildDate)
		fmt.Printf("OS: %s\n", runtime.GOOS)
		fmt.Printf("Arch: %s\n", runtime.GOARCH)
		os.Exit(1)
	}

	// Write panics to the log file too, because stderr is not available
	// in some cases (e.g. Windows GUI build, autostart).
	defer func() {
		if r := recover(); r != nil {
			log.Errorf("kanata-tray panicked: %v\n%s", r, debug.Stack())
			panic(r)
		}
	}()

	err := mainImpl()
	if err != nil {
		log.Errorf("kanata-tray exited with an error: %v", err)
		os.Exit(1)
	}
}

// Try to resolve config dir, return first that matches. Order:
// 1. $KANATA_TRAY_CONFIG_DIR, if set
// 2. The same dir as executable, if it contains kanata-tray.toml
// 3. $XDG_CONFIG_HOME/kanata-tray (On Linux; Other OSes have their own local config path too)
func figureOutConfigDir() string {
	if v := os.Getenv("KANATA_TRAY_CONFIG_DIR"); v != "" {
		return v
	}
	exePath, err := exePath()
	if err != nil {
		log.Errorf("Failed to get kanata-tray executable path, can't check if kanata-tray.toml is there. Error: %v", err)
	} else {
		exeDir := filepath.Dir(exePath)
		if _, err := os.Stat(filepath.Join(exeDir, configFileName)); !os.IsNotExist(err) {
			return exeDir
		}
	}
	return configdir.LocalConfig("kanata-tray")
}

func exePath() (string, error) {
	exePath, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("os.Executable: %v", err)
	}
	exePath, err = filepath.EvalSymlinks(exePath)
	if err != nil {
		return "", fmt.Errorf("filepath.EvalSymlinks: %v", err)
	}
	return exePath, nil
}

func mainImpl() error {
	log.SetLevel(log.Lvl(*logLevel))

	if int(*logLevel) <= int(log.DEBUG) {
		log.SetHeader(`${time_rfc3339_nano} ${level} ${short_file}:${line}`)
	} else {
		log.SetHeader(`${time_rfc3339_nano} ${level}`)
	}

	var logDir string
	if v := os.Getenv("KANATA_TRAY_LOG_DIR"); v != "" {
		var err error
		logDir, err = filepath.EvalSymlinks(v)
		if err != nil {
			return fmt.Errorf("filepath.EvalSymlinks on KANATA_TRAY_LOG_DIR failed: %v", err)
		}
	} else {
		exePath, err := exePath()
		if err != nil {
			return fmt.Errorf("failed to determine kanata-tray executable path: %v", err)
		}
		exeDirPath := filepath.Dir(exePath)
		logDir = exeDirPath
	}

	logFilepath := filepath.Join(logDir, logFilename)
	logFile, err := os.Create(logFilepath)
	if err != nil {
		return fmt.Errorf("failed to create %s file: %v", logFilename, err)
	}
	// Check if stderr is available. Specifically it won't be, when running
	// Windows binary compiled with -H=windowsgui ldflag.
	_, err = os.Stderr.Stat()
	if err != nil {
		log.SetOutput(logFile)
	} else {
		log.SetOutput(io.MultiWriter(stripansi.StripANSIColorWriter(logFile), os.Stderr))
		// The logger drops color for a MultiWriter, so re-enable
		// it for a real terminal.
		if isatty.IsTerminal(os.Stderr.Fd()) {
			log.EnableColor()
		}
	}

	log.Infof("kanata-tray [version=%s, commit=%s, build_date=%s] starting", buildVersion, buildHash, buildDate)

	configFolder := figureOutConfigDir()
	log.Infof("kanata-tray config folder: %s", configFolder)
	log.Infof("kanata-tray log folder: %s", logDir)

	// Create <configFolder> and <configFolder>/icons if needed.
	err = os.MkdirAll(filepath.Join(configFolder, "icons"), os.ModePerm)
	if err != nil {
		return fmt.Errorf("failed to create directory: %v", err)
	}

	err = os.Chdir(configFolder)
	if err != nil {
		return fmt.Errorf("failed to change directory: %v", err)
	}

	cfgPath := filepath.Join(configFolder, configFileName)
	cfgText, err := config.ReadOrCreateConfigFile(cfgPath, defaultconfig.DefaultConfigContent)
	if err != nil {
		return fmt.Errorf("ReadOrCreateConfigFile failed: %v", err)
	}

	cfg, err := config.ParseConfig(cfgText, defaultconfig.DefaultConfigContent)
	if err != nil {
		return fmt.Errorf("while parsing config file %s: %v", cfgPath, err)
	}
	layerIcons := app_pkg.ResolveIcons(configFolder, cfg)

	err = status_icons.CreateDefaultStatusIconsDirIfNotExists(configFolder)
	if err != nil {
		return fmt.Errorf("CreateDefaultStatusIconsDirIfNotExists: %v", err)
	}
	err = status_icons.LoadCustomStatusIcons(configFolder)
	if err != nil {
		return fmt.Errorf("LoadCustomStatusIcons: %v", err)
	}

	settings := app_pkg.Settings{
		LayerIcons:   layerIcons,
		LogFilepath:  logFilepath,
		ConfigFolder: configFolder,
	}

	sup, err := supervisor.NewSupervisorFromConfig(*cfg)
	if err != nil {
		return err
	}
	go sup.Run()
	if cfg.General.ControlServerEnable {
		ln, err := controlserver.ListenTCP(cfg.General.ControlServerPort)
		if err != nil {
			log.Errorf("control server: %v", err)
		} else {
			go func() {
				err := controlserver.Serve(sup, ln)
				log.Errorf("control server at %s failed: %v", ln.Addr(), err)
			}()
		}
	}

	backend := app_pkg.InProcessBackend(sup)
	snapshot, events, unsubscribe := app_pkg.SubscribeRetrying(backend)
	app := app_pkg.NewSystrayApp(backend, settings)

	onReady := func() {
		app.Start(snapshot, events, unsubscribe)
		// In theory autorun could run before app.Start, because supervisor can run fully headless,
		// but worst case is worse: if attempted to run kanata-tray without display (e.g. login tty),
		// it would unrecoverably crash from C (gtk_init) and leave orphaned kanata instances running.
		// It's most likely not what we want, because e.g. if managed by systemd (or similar), it could
		// keep spamming kanata processes if it has configured retry-on-fail.
		if err := sup.StartAllDefaultPresets(); err != nil {
			log.Errorf("autorun: %v", err)
		}
	}

	sigCh := make(chan os.Signal, 10)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)

	go func() {
		sig := <-sigCh
		log.Warnf("Received exit signal (%s)", sig)
		sup.Shutdown(6 * time.Second)
		os.Exit(1)
	}()

	onExit := func() {
		sup.Shutdown(6 * time.Second)
	}

	// On macOS, systray.Run never returns: quitting terminates the process.
	// Put all cleanup in onExit, not after this call.
	systray.Run(onReady, onExit)

	return nil
}
