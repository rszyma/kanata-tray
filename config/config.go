package config

import (
	"fmt"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/expr-lang/expr"
	"github.com/k0kubun/pp/v3"
	"github.com/kr/pretty"
	"github.com/labstack/gommon/log"
	"github.com/pelletier/go-toml/v2"
	tomlu "github.com/pelletier/go-toml/v2/unstable"
	"github.com/rszyma/kanata-tray/lib"

	_ "embed"
)

type Config struct {
	PresetDefaults Preset
	General        GeneralConfigOptions
	Presets        *lib.OrderedMap[string, *Preset]
}

type Preset struct {
	Autorun            bool
	KanataExecutable   string
	KanataConfig       string
	TcpPort            int
	LayerIcons         map[string]string
	Hooks              Hooks
	ExtraArgs          []string
	ExtraEnv           map[string]string
	AutorestartOnCrash bool
}

func (m *Preset) GoString() string {
	pp.Default.SetColoringEnabled(false)
	return pp.Sprintf("%s", m)
}

type GeneralConfigOptions struct {
	AllowConcurrentPresets bool
	ControlServerEnable    bool
	ControlServerPort      int
	ServeKanataLogs        bool
}

// Parsed hooks that contain list of args.
type Hooks struct {
	PreStart       [][]string
	PostStart      [][]string
	PostStartAsync [][]string
	PostStop       [][]string
}

// =========
// All golang toml parsers suck :/

type config struct {
	PresetDefaults *preset               `toml:"defaults"`
	General        *generalConfigOptions `toml:"general"`
	Presets        map[string]preset     `toml:"presets"`
}

type preset struct {
	AutorunExpr        any               `toml:"autorun"`
	KanataExecutable   *string           `toml:"kanata_executable"`
	KanataConfig       *string           `toml:"kanata_config"`
	TcpPort            *int              `toml:"tcp_port"`
	LayerIcons         map[string]string `toml:"layer_icons"`
	Hooks              *hooks            `toml:"hooks"`
	ExtraArgs          extraArgs         `toml:"extra_args"`
	ExtraEnv           map[string]string `toml:"extra_env"`
	AutorestartOnCrash *bool             `toml:"autorestart_on_crash"`
}

// TODO: move this to toml parser?
func (p *preset) applyDefaults(defaults *preset) {
	if p.AutorunExpr == nil {
		p.AutorunExpr = defaults.AutorunExpr
	}
	if p.KanataExecutable == nil {
		p.KanataExecutable = defaults.KanataExecutable
	}
	if p.KanataConfig == nil {
		p.KanataConfig = defaults.KanataConfig
	}
	if p.TcpPort == nil {
		p.TcpPort = defaults.TcpPort
	}
	//// Excluding layer icons is intended because they are handled specially.
	//
	// if p.LayerIcons == nil {
	// 	p.LayerIcons = defaults.LayerIcons
	// }
	if p.Hooks == nil {
		p.Hooks = defaults.Hooks
	}
	if p.ExtraArgs == nil {
		p.ExtraArgs = defaults.ExtraArgs
	}
	if p.ExtraEnv == nil {
		p.ExtraEnv = defaults.ExtraEnv
	}
	if p.AutorestartOnCrash == nil {
		p.AutorestartOnCrash = defaults.AutorestartOnCrash
	}
}

func (p *preset) IntoExported(name string) (*Preset, error) {
	result := &Preset{}
	if p.AutorunExpr != nil {
		switch autorunExpr := p.AutorunExpr.(type) {
		case bool:
			result.Autorun = autorunExpr
		case string:
			hostname := ""
			if strings.Contains(autorunExpr, "hostname") {
				h, err := os.Hostname()
				if err != nil {
					return nil, fmt.Errorf("while calling os.Hostname: %s", err)
				}
				hostname = h
			}
			env := map[string]any{
				"linux":   runtime.GOOS == "linux",
				"windows": runtime.GOOS == "windows",
				"darwin":  runtime.GOOS == "darwin",
				"env": func(key string) string {
					return os.Getenv(key)
				},
				"hostname": hostname,
			}
			program, err := expr.Compile(autorunExpr, expr.AsBool(), expr.Env(env))
			if err != nil {
				return nil, fmt.Errorf("while parsing autorun expression: %s", err)
			}
			output, err := expr.Run(program, env)
			if err != nil {
				return nil, fmt.Errorf("while evaluating autorun expression: %s", err)
			}
			outputBool := output.(bool)
			result.Autorun = outputBool
			log.Infof("autorun for preset '%s' evaluated %s (expr: '%s')", name, strconv.FormatBool(outputBool), autorunExpr)
		default:
			return nil, fmt.Errorf("autorun has invalid type. Supported types: boolean, string")
		}
	}
	if p.KanataExecutable != nil {
		result.KanataExecutable = *p.KanataExecutable
	}
	if p.KanataConfig != nil {
		result.KanataConfig = *p.KanataConfig
	}
	if p.TcpPort != nil {
		result.TcpPort = *p.TcpPort
	}
	if p.LayerIcons != nil {
		result.LayerIcons = p.LayerIcons
	}
	if p.Hooks != nil {
		x, err := p.Hooks.intoExported()
		if err != nil {
			return nil, err
		}
		result.Hooks = *x
	}
	if p.ExtraArgs != nil {
		x, err := p.ExtraArgs.intoExported()
		if err != nil {
			return nil, err
		}
		result.ExtraArgs = x
	}
	if p.ExtraEnv != nil {
		result.ExtraEnv = p.ExtraEnv
	}
	if p.AutorestartOnCrash != nil {
		result.AutorestartOnCrash = *p.AutorestartOnCrash
	}
	return result, nil
}

type generalConfigOptions struct {
	AllowConcurrentPresets *bool `toml:"allow_concurrent_presets"`
	ControlServerEnable    *bool `toml:"control_server_enable"`
	ControlServerPort      *int  `toml:"control_server_port"`
	ServeKanataLogs        *bool `toml:"serve_kanata_logs"`
}

func (g *generalConfigOptions) IntoExported() GeneralConfigOptions {
	if g == nil {
		return GeneralConfigOptions{}
	}
	var G GeneralConfigOptions
	if g.AllowConcurrentPresets != nil {
		G.AllowConcurrentPresets = *g.AllowConcurrentPresets
	}
	if g.ControlServerEnable != nil {
		G.ControlServerEnable = *g.ControlServerEnable
	}
	if g.ControlServerPort != nil {
		G.ControlServerPort = *g.ControlServerPort
	}
	if g.ServeKanataLogs != nil {
		G.ServeKanataLogs = *g.ServeKanataLogs
	}
	return G
}

type hooks struct {
	CmdTemplate    []string `toml:"cmd_template"`
	PreStart       []string `toml:"pre-start"` // TODO: rename to snake case.
	PostStart      []string `toml:"post-start"`
	PostStartAsync []string `toml:"post-start-async"`
	PostStop       []string `toml:"post-stop"`
}

type cmdTempl struct {
	inner [](func(s string) string)
}

func newCmdTemplFromRaw(cmdTemplate []string) (*cmdTempl, error) {
	var r = new(cmdTempl)
	var fmtSeqCount int

	for _, arg := range cmdTemplate {
		fmtSeqCount += strings.Count(arg, "{}")
		arg := arg
		r.inner = append(r.inner, func(s string) string {
			return strings.ReplaceAll(arg, "{}", s)
		})
	}

	if fmtSeqCount != 1 {
		return nil, fmt.Errorf(
			"expected exactly one occurence of {}, found %d",
			fmtSeqCount,
		)
	}

	return r, nil
}

func (t *cmdTempl) apply(s string) (finalArgv []string) {
	for _, fn := range t.inner {
		finalArgv = append(finalArgv, fn(s))
	}
	return finalArgv
}

func (t *cmdTempl) applyMany(xs []string) [][]string {
	var results [][]string
	for _, x := range xs {
		results = append(results, t.apply(x))
	}
	return results
}

func (p *hooks) intoExported() (*Hooks, error) {
	cmdTemplate := p.CmdTemplate
	if cmdTemplate == nil {
		if runtime.GOOS == "windows" {
			cmdTemplate = []string{"{}"} // TODO: better default? maybe powershell?
		} else {
			cmdTemplate = []string{"/bin/sh", "-c", "{}"}
		}
	}
	templ, err := newCmdTemplFromRaw(cmdTemplate)
	if err != nil {
		return nil, fmt.Errorf("while parsing cmd_template: %w", err)
	}
	return &Hooks{
		PreStart:       templ.applyMany(p.PreStart),
		PostStart:      templ.applyMany(p.PostStart),
		PostStartAsync: templ.applyMany(p.PostStartAsync),
		PostStop:       templ.applyMany(p.PostStop),
	}, nil
}

type extraArgs []string

func (e extraArgs) intoExported() ([]string, error) {
	for _, s := range e {
		if strings.HasPrefix(s, "--port") || strings.HasPrefix(s, "-p") {
			return nil, fmt.Errorf("port argument is not allowed in extra_args, use tcp_port instead")
		}
	}
	return e, nil
}

func ReadOrCreateConfigFile(configPath string, cfgDefaultText string) (string, error) {
	if _, err := os.Stat(configPath); os.IsNotExist(err) {
		log.Infof("Config file doesn't exist. Creating default config. Path: '%s'", configPath)
		err = os.WriteFile(configPath, []byte(cfgDefaultText), os.FileMode(0600))
		if err != nil {
			return "", fmt.Errorf("while writing default config file to '%s': %v", configPath, err)
		}
		return cfgDefaultText, nil
	}
	content, err := os.ReadFile(configPath)
	if err != nil {
		return "", fmt.Errorf("while reading config file from '%s': %v", configPath, err)
	}
	return string(content), nil
}

func ParseConfig(cfgText string, cfgDefaultText string) (*Config, error) {
	var cfg *config = &config{}
	var err error

	err = toml.Unmarshal([]byte(cfgDefaultText), &cfg)
	if err != nil {
		panic(fmt.Errorf("failed to parse default config: %v", err))
	}
	// temporarily remove default presets
	presetsFromDefaultConfig := cfg.Presets
	cfg.Presets = nil

	err = toml.NewDecoder(strings.NewReader(cfgText)).Decode(&cfg)
	if err != nil {
		return nil, fmt.Errorf("while decoding toml: %v", err)
	}

	// Golang don't keep track of map insertion order,
	// neither the toml lib we use provide us this info,
	// so we need to hack something up to get the original declaration order.
	presetNames, err := presetsOrder(cfgText)
	if err != nil {
		panic(fmt.Errorf("failed presetsOrder: %v", err))
	}

	// If parsed config has no presets, populate it with preset(s) from default config.
	if cfg.Presets == nil {
		cfg.Presets = presetsFromDefaultConfig
		defaultPresetNames, err := presetsOrder(cfgDefaultText)
		if err != nil {
			panic(fmt.Errorf("failed presetsOrder for default config: %v", err))
		}
		presetNames = defaultPresetNames
	}

	defaultsExported, err := cfg.PresetDefaults.IntoExported("<default>")
	if err != nil {
		return nil, err
	}
	var cfg2 *Config = &Config{
		PresetDefaults: *defaultsExported,
		General:        cfg.General.IntoExported(),
		Presets:        lib.NewOrderedMap[string, *Preset](),
	}

	if len(presetNames) != len(cfg.Presets) {
		panic(fmt.Errorf(
			"found %d presets, but got order for %d presets: %q",
			len(cfg.Presets), len(presetNames), presetNames,
		))
	}
	for _, presetName := range presetNames {
		p, ok := cfg.Presets[presetName]
		if !ok {
			panic(fmt.Errorf("got order for unknown preset '%s'", presetName))
		}
		p.applyDefaults(cfg.PresetDefaults)
		exported, err := p.IntoExported(presetName)
		if err != nil {
			return nil, fmt.Errorf("preset '%s': %s", presetName, err)
		}
		cfg2.Presets.Set(presetName, exported)
	}

	log.Debugf("loaded config: %s", pretty.Sprint(cfg2))
	return cfg2, nil
}

// Returns an array of preset names from config in order of declaration.
//
// A preset can be declared in many ways, for example:
//   - with a table header: `[presets.'name']` or `[presets.'name'.hooks]`,
//   - with a key in the `[presets]` table: `'name' = { ... }` or `'name'.autorun = true`,
//   - with a dotted key: `presets.'name'.autorun = true`,
//   - with a key in an inline table: `presets = { 'name' = { ... } }`.
func presetsOrder(cfgText string) ([]string, error) {
	names := []string{}
	seen := map[string]bool{}
	addName := func(name string) {
		if !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}

	// Key of the last table header, e.g. ["presets", "name"] for `[presets.'name']`.
	var tableKey []string

	p := tomlu.Parser{}
	p.Reset([]byte(cfgText))

	// iterate over all top level expressions
	for p.NextExpression() {
		e := p.Expression()

		// Full key of the expression, starting from the root table.
		var key []string
		switch e.Kind {
		case tomlu.Table, tomlu.ArrayTable:
			tableKey = keyAsStrings(e.Key())
			key = tableKey
		case tomlu.KeyValue:
			key = slices.Concat(tableKey, keyAsStrings(e.Key()))
			if len(key) == 1 && key[0] == "presets" && e.Value().Kind == tomlu.InlineTable {
				it := e.Value().Children()
				for it.Next() {
					addName(keyAsStrings(it.Node().Key())[0])
				}
			}
		default:
			continue
		}

		if len(key) >= 2 && key[0] == "presets" {
			addName(key[1])
		}
	}
	if err := p.Error(); err != nil {
		return nil, err
	}

	return names, nil
}

// helper to transfor a key iterator to a slice of strings
func keyAsStrings(it tomlu.Iterator) []string {
	var parts []string
	for it.Next() {
		n := it.Node()
		parts = append(parts, string(n.Data))
	}
	return parts
}
