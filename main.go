package main

import (
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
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
	"github.com/rszyma/kanata-tray/daemonclient"
	"github.com/rszyma/kanata-tray/status_icons"
	"github.com/rszyma/kanata-tray/stripansi"
	"github.com/rszyma/kanata-tray/supervisor"
)

var (
	buildVersion string = "not_set"
	buildHash    string = "not_set"
	buildDate    string = "not_set"
)

// Separate sets only group the flags in --help; all of them are parsed by pflag.CommandLine.
var (
	modeFlags    = pflag.NewFlagSet("modes", pflag.ExitOnError)
	uiFlags      = pflag.NewFlagSet("ui", pflag.ExitOnError)
	generalFlags = pflag.NewFlagSet("general", pflag.ExitOnError)
)

var (
	daemon = modeFlags.Bool("daemon", false, "Run presets and serve the control API, without a tray icon.")
	ui     = modeFlags.Bool("ui", false, "Show the tray icon of a running --daemon, without running presets.")

	connect = uiFlags.String("connect", "", "host:port of the daemon, or the path of a Unix socket (default: from [general] in own config).")

	logLevel = generalFlags.Uint("log-level", uint(log.INFO), "Set log level for kanata-tray (1-debug, 2-info, 3-warn) (NOTE: doesn't affect kanata logging level).")
	version  = generalFlags.Bool("version", false, "Print the version and exit.")
	help     = generalFlags.Bool("help", false, "Print help and exit.")
)

func init() {
	pflag.CommandLine.AddFlagSet(modeFlags)
	pflag.CommandLine.AddFlagSet(uiFlags)
	pflag.CommandLine.AddFlagSet(generalFlags)
	pflag.Usage = func() { printHelp(os.Stderr) }
}

func printHelp(w io.Writer) {
	fmt.Fprintln(w, "kanata-tray: tray icon for kanata")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Modes (default: both in one process):")
	printUsages(w, modeFlags)
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Options for --ui:")
	printUsages(w, uiFlags)
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Options:")
	printUsages(w, generalFlags)
	fmt.Fprint(w, additional_help)
}

// pflag pads each set to its own widest flag, so take the lines from the combined set to keep
// the descriptions of all groups in one column.
func printUsages(w io.Writer, fs *pflag.FlagSet) {
	lines := strings.Split(pflag.CommandLine.FlagUsages(), "\n")
	fs.VisitAll(func(f *pflag.Flag) {
		for _, line := range lines {
			name, _, _ := strings.Cut(strings.TrimSpace(line), " ")
			if name == "--"+f.Name {
				fmt.Fprintln(w, line)
			}
		}
	})
}

const (
	configFileName = "kanata-tray.toml"
)

// Each mode has its own log file, so a daemon and a UI can run side by side.
func modeLogFilename() string {
	switch {
	case *daemon:
		return "kanata_tray_daemon_lastrun.log"
	case *ui:
		return "kanata_tray_ui_lastrun.log"
	}
	return "kanata_tray_lastrun.log"
}

const additional_help = `
Environment Variables:
      KANATA_TRAY_CONFIG_DIR - sets custom config directory
      KANATA_TRAY_LOG_DIR - sets custom log directory (default is same folder as the binary)

`

func main() {
	pflag.Parse()

	if *help {
		printHelp(os.Stdout)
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

	if *daemon && *ui {
		return fmt.Errorf("--daemon and --ui are mutually exclusive")
	}
	if *connect != "" && !*ui {
		return fmt.Errorf("--connect requires --ui")
	}

	logFilepath := filepath.Join(logDir, modeLogFilename())
	logFlags := os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	if os.Getenv(app_pkg.RestartedEnv) != "" {
		// Keep the log of the process this one replaces, it says why it restarted.
		logFlags = os.O_WRONLY | os.O_CREATE | os.O_APPEND
		os.Unsetenv(app_pkg.RestartedEnv)
	}
	logFile, err := os.OpenFile(logFilepath, logFlags, 0o644)
	if err != nil {
		return fmt.Errorf("failed to create %s file: %v", logFilepath, err)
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

	err = os.MkdirAll(configFolder, os.ModePerm)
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
	if *daemon {
		return runDaemon(cfg)
	}

	err = os.MkdirAll(filepath.Join(configFolder, "icons"), os.ModePerm)
	if err != nil {
		return fmt.Errorf("failed to create directory: %v", err)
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

	if *ui {
		return runUI(cfg, settings)
	}
	return runCombined(cfg, settings)
}

func startControlServer(port int, sup *supervisor.Supervisor) error {
	ln, err := controlserver.ListenTCP(port)
	if err != nil {
		return fmt.Errorf("control server: %v", err)
	}
	go func() {
		err := controlserver.Serve(sup, ln)
		log.Errorf("control server at %s failed: %v", ln.Addr(), err)
	}()
	return nil
}

func waitForExitSignal() os.Signal {
	sigCh := make(chan os.Signal, 10)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	sig := <-sigCh
	log.Warnf("Received exit signal (%s)", sig)
	return sig
}

func runDaemon(cfg *config.Config) error {
	sup, err := supervisor.NewSupervisorFromConfig(*cfg)
	if err != nil {
		return err
	}
	go sup.Run()
	if cfg.General.ControlServerEnable {
		if err := startControlServer(cfg.General.ControlServerPort, sup); err != nil {
			return err
		}
	} else {
		log.Warnf("control_server_enable is not set; nothing can connect to this daemon")
	}
	if err := sup.StartAllDefaultPresets(); err != nil {
		return err
	}
	waitForExitSignal()
	sup.Shutdown(6 * time.Second)
	return nil
}

func runCombined(cfg *config.Config, settings app_pkg.Settings) error {
	sup, err := supervisor.NewSupervisorFromConfig(*cfg)
	if err != nil {
		return err
	}
	go sup.Run()
	if cfg.General.ControlServerEnable {
		if err := startControlServer(cfg.General.ControlServerPort, sup); err != nil {
			log.Errorf("%v", err)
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
		// Use --daemon to run presets without a display.
		if err := sup.StartAllDefaultPresets(); err != nil {
			log.Errorf("autorun: %v", err)
		}
	}

	go func() {
		waitForExitSignal()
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

func runUI(cfg *config.Config, settings app_pkg.Settings) error {
	addr := *connect
	if addr == "" {
		if !cfg.General.ControlServerEnable {
			return fmt.Errorf("no daemon address: pass --connect, or set control_server_enable in [general]")
		}
		addr = fmt.Sprintf("127.0.0.1:%d", cfg.General.ControlServerPort)
	}
	client := daemonclient.NewClient(addr)

	go func() {
		waitForExitSignal()
		os.Exit(0)
	}()

	snapshot, events, unsubscribe := app_pkg.SubscribeRetrying(client)
	log.Infof("connected to the daemon at %s", addr)

	app := app_pkg.NewSystrayApp(client, settings)
	// On macOS, systray.Run never returns: quitting terminates the process.
	// Any cleanup goes in an onExit (the nil argument), not after this call.
	systray.Run(func() { app.Start(snapshot, events, unsubscribe) }, nil)
	return nil
}
