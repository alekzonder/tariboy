// Package config resolves the shared local settings without initializing storage.
package config

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/alekzonder/tariboy/next/libs/authkit"
	"github.com/alekzonder/tariboy/next/libs/diagnostickit"
	"github.com/alekzonder/tariboy/next/libs/mailkit"
	"gopkg.in/yaml.v3"
)

type Config struct {
	AllowedOrigins    string          `yaml:"allowed_origins" json:"allowed_origins,omitempty"`
	Context           string          `yaml:"-" json:"-"`
	Mode              string          `yaml:"mode" json:"mode,omitempty"`
	AdminListen       string          `yaml:"admin_listen" json:"admin_listen,omitempty"`
	AuthRecovery      bool            `yaml:"-" json:"auth_recovery,omitempty"`
	Auth              authkit.Options `yaml:"auth" json:"auth,omitzero"`
	ThreadIdleTimeout time.Duration   `yaml:"thread_idle_timeout" json:"thread_idle_timeout,omitzero"`
	Mail              Mail            `yaml:"mail" json:"mail,omitzero"`
	Operations        Operations      `yaml:"operations" json:"operations,omitzero"`
	Logging           Logging         `yaml:"logging" json:"logging,omitzero"`
	Tracing           Tracing         `yaml:"tracing" json:"tracing,omitzero"`
	Telemetry         Telemetry       `yaml:"telemetry" json:"telemetry,omitzero"`
	File              string          `yaml:"-" json:"file"`
	BaseDir           string          `yaml:"base_dir" json:"base_dir"`
	RuntimeRoot       string          `yaml:"runtime_dir" json:"runtime_dir"`
	RuntimeDir        string          `yaml:"-" json:"runtime_path"`
	ShimBin           string          `yaml:"shim_bin" json:"shim_bin"`
	MailBin           string          `yaml:"mail_bin" json:"mail_bin"`
	Listen            string          `yaml:"listen" json:"listen"`
	TokenFile         string          `yaml:"token_file" json:"token_file"`
	Proxy             Proxy           `yaml:"proxy" json:"proxy"`
}

func (p Proxy) CheckStartup() error {
	if !p.Enabled {
		return diagnostickit.New("proxy.configuration", "Remove proxy.enabled: false, --proxy=false or TARIBOY_PROXY=false").WithHint("The local AI proxy is automatic. Set proxy.transcript_bodies: false to disable body storage.")
	}
	if p.OpenAIKeyFile != "" || p.AnthropicKeyFile != "" {
		return diagnostickit.New("proxy.configuration", "Remove the obsolete OpenAI or Anthropic proxy key file setting").WithHint("Sign into the same account in the provider CLI before restarting.")
	}
	return nil
}

type Proxy struct {
	ExplicitRates    bool    `yaml:"-" json:"explicit_rates,omitempty"`
	TranscriptBodies bool    `yaml:"transcript_bodies" json:"transcript_bodies,omitzero"`
	Enabled          bool    `yaml:"enabled" json:"enabled"`
	Listen           string  `yaml:"listen" json:"listen"`
	OpenAIURL        string  `yaml:"openai_url" json:"openai_url"`
	AnthropicURL     string  `yaml:"anthropic_url" json:"anthropic_url"`
	OpenAIKeyFile    string  `yaml:"openai_key_file" json:"openai_key_file"`
	AnthropicKeyFile string  `yaml:"anthropic_key_file" json:"anthropic_key_file"`
	InputPerMillion  float64 `yaml:"input_per_million" json:"input_per_million"`
	OutputPerMillion float64 `yaml:"output_per_million" json:"output_per_million"`
	AgentBudget      float64 `yaml:"agent_budget" json:"agent_budget"`
	IterationBudget  float64 `yaml:"iteration_budget" json:"iteration_budget"`
}

// ExplicitHelpers resolves overrides only. Default siblings follow the active version.
func (c Config) ExplicitHelpers() ([]string, error) {
	var paths []string
	for _, value := range []string{c.ShimBin, c.MailBin} {
		if value == "" {
			continue
		}
		path, err := Helper(value, value)
		if err != nil {
			return nil, err
		}
		paths = append(paths, path)
	}
	return paths, nil
}

// Fingerprint lets the updater verify the resolved launch settings without storing credentials.
func (c Config) Fingerprint() string {
	// Keep the updater fingerprint stable for installations without mail overrides.
	if c.Mail.Policy == mailkit.DefaultPolicy() {
		c.Mail = Mail{}
	}
	helpers, err := c.ExplicitHelpers()
	if err != nil {
		return ""
	}
	data, err := json.Marshal(struct {
		Config
		Helpers []string `json:"helpers,omitempty"`
	}{c, helpers})
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func (c Config) Socket() string  { return filepath.Join(c.RuntimeDir, "rpc.sock") }
func (c Config) PIDFile() string { return filepath.Join(c.RuntimeDir, "daemon.json") }
func (c Config) Log() string     { return filepath.Join(c.BaseDir, "logs", "daemon.log") }

func Flags() *flag.FlagSet { return flags(&Config{Proxy: Proxy{TranscriptBodies: true}}) }

func LaunchFlags(c *Config) *flag.FlagSet {
	f := flags(c)
	p := &c.Proxy
	f.BoolVar(&p.Enabled, "proxy", p.Enabled, "")
	f.StringVar(&p.OpenAIKeyFile, "proxy-openai-key-file", p.OpenAIKeyFile, "")
	f.StringVar(&p.AnthropicKeyFile, "proxy-anthropic-key-file", p.AnthropicKeyFile, "")
	return f
}

func flags(c *Config) *flag.FlagSet {
	f := flag.NewFlagSet("tariboyd", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	f.StringVar(&c.File, "config", c.File, "YAML configuration file")
	f.StringVar(&c.BaseDir, "base-dir", c.BaseDir, "shared data directory")
	f.StringVar(&c.RuntimeRoot, "runtime-dir", c.RuntimeRoot, "parent directory for private sockets")
	f.DurationVar(&c.ThreadIdleTimeout, "thread-idle-timeout", c.ThreadIdleTimeout, "unload idle resumable threads (default 15m)")
	f.StringVar(&c.ShimBin, "shim-bin", c.ShimBin, "shim executable")
	f.StringVar(&c.MailBin, "mail-bin", c.MailBin, "mail executable")
	authFlags(f, c)
	f.StringVar(&c.Listen, "listen", c.Listen, "operator TCP address")
	f.StringVar(&c.TokenFile, "token-file", c.TokenFile, "TCP bearer token file")
	p := &c.Proxy
	f.BoolVar(&p.TranscriptBodies, "proxy-transcript-bodies", p.TranscriptBodies, "store sensitive request and response bodies on disk (may use substantial space)")
	f.StringVar(&p.Listen, "proxy-listen", p.Listen, "proxy loopback address")
	f.StringVar(&p.OpenAIURL, "proxy-openai-url", p.OpenAIURL, "OpenAI upstream")
	f.StringVar(&p.AnthropicURL, "proxy-anthropic-url", p.AnthropicURL, "Anthropic upstream")
	f.Float64Var(&p.InputPerMillion, "proxy-input-per-million", p.InputPerMillion, "USD per million input tokens")
	f.Float64Var(&p.OutputPerMillion, "proxy-output-per-million", p.OutputPerMillion, "USD per million output tokens")
	f.Float64Var(&p.AgentBudget, "proxy-agent-budget", p.AgentBudget, "USD per agent")
	f.Float64Var(&p.IterationBudget, "proxy-iteration-budget", p.IterationBudget, "USD per iteration")
	return f
}
func Help(w io.Writer) { f := Flags(); f.SetOutput(w); f.PrintDefaults() }

func Load(args []string) (Config, error) {
	return load(args, nil)
}

func load(args []string, data []byte) (Config, error) {
	var c Config
	c.Mail.Policy = mailkit.DefaultPolicy()
	c.Proxy.Enabled, c.Proxy.TranscriptBodies = true, true
	home, err := os.UserHomeDir()
	if err == nil {
		c.BaseDir = filepath.Join(home, ".tariboy-next")
	}
	c.RuntimeRoot = "/tmp"
	var overrides Config
	f := LaunchFlags(&overrides)
	if err := f.Parse(args); err != nil {
		return c, err
	}
	if f.NArg() != 0 {
		return c, errors.New("unexpected daemon arguments")
	}
	selected := map[string]string{}
	f.Visit(func(v *flag.Flag) { selected[v.Name] = v.Value.String() })
	f.VisitAll(func(v *flag.Flag) {
		key := "TARIBOY_" + strings.ToUpper(strings.ReplaceAll(v.Name, "-", "_"))
		if _, ok := selected[v.Name]; !ok && os.Getenv(key) != "" {
			selected[v.Name] = os.Getenv(key)
		}
	})
	c.File = selected["config"]
	if base := selected["base-dir"]; base != "" {
		c.BaseDir = base
	}
	explicit := c.File != ""
	if !explicit {
		if c.BaseDir == "" {
			return c, errors.New("set HOME or specify --base-dir")
		}
		c.File = filepath.Join(c.BaseDir, "config.yaml")
	}
	if data == nil {
		data, err = readFile(c.File, explicit, 0)
		if err != nil {
			return c, err
		}
	}
	if err := decode(&c, data); err != nil {
		return c, err
	}
	values := LaunchFlags(&c)
	for key, value := range selected {
		if key == "proxy-input-per-million" || key == "proxy-output-per-million" {
			c.Proxy.ExplicitRates = true
		}
		if values.Set(key, value) != nil {
			return c, fmt.Errorf("invalid setting for --%s", key)
		}
	}
	if err := c.resolve(); err != nil {
		return c, err
	}
	return c, nil
}

func readFile(path string, explicit bool, flags int) ([]byte, error) {
	f, err := os.OpenFile(path, flags|os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) && !explicit {
		return []byte{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return nil, errors.New("expected a regular configuration file of at most 1 MiB")
	}
	data, err := io.ReadAll(io.LimitReader(f, 1<<20+1))
	if err != nil || len(data) > 1<<20 {
		return nil, errors.New("cannot read configuration file")
	}
	return data, nil
}

func decode(c *Config, data []byte) error {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(c); err == io.EOF {
		return nil
	} else if err != nil || dec.Decode(new(any)) != io.EOF {
		return fmt.Errorf("invalid configuration in %s (expected one YAML mapping with known fields)", c.File)
	}
	var fields struct{ Proxy map[string]any }
	if err := yaml.Unmarshal(data, &fields); err != nil {
		return errors.New("invalid proxy settings")
	}
	c.Proxy.ExplicitRates = fields.Proxy["input_per_million"] != nil || fields.Proxy["output_per_million"] != nil
	return nil
}

func (c *Config) resolve() error {
	if c.ThreadIdleTimeout < 0 {
		return errors.New("negative thread idle timeout")
	}
	if !filepath.IsAbs(c.BaseDir) || !filepath.IsAbs(c.RuntimeRoot) {
		return errors.New("base and runtime directories must be absolute")
	}
	if !validHelper(c.ShimBin) || !validHelper(c.MailBin) {
		return errors.New("shim and mail helpers must be absolute paths or commands")
	}
	c.BaseDir = filepath.Clean(c.BaseDir)
	sum := sha256.Sum256([]byte(c.BaseDir))
	c.RuntimeDir = filepath.Join(c.RuntimeRoot, fmt.Sprintf("tbn-%d-%x", os.Getuid(), sum[:8]))
	if len(c.RuntimeDir) > 74 {
		return errors.New("runtime path too long for Unix sockets, choose a shorter --runtime-dir")
	}
	if c.Proxy.Listen != "" {
		a, err := netip.ParseAddrPort(c.Proxy.Listen)
		if err != nil || !a.Addr().IsLoopback() {
			return errors.New("proxy listen address must be a loopback IP and port")
		}
	}
	if err := c.access(); err != nil {
		return err
	}
	if err := c.Proxy.validate(); err != nil {
		return err
	}
	if _, err := c.telemetryOptions(); err != nil {
		return err
	}
	if err := c.Mail.resolve(); err != nil {
		return err
	}
	if _, err := c.Operations.Policy(); err != nil {
		return err
	}
	return c.resolveCredentials()
}

func (c *Config) resolveCredentials() error {
	for _, path := range []*string{&c.TokenFile, &c.Proxy.OpenAIKeyFile, &c.Proxy.AnthropicKeyFile, &c.Telemetry.OTLP.TokenFile} {
		if *path != "" && !filepath.IsAbs(*path) {
			dir, err := os.Getwd()
			if err != nil {
				return err
			}
			// Preserve .. across symlinks just as opening the relative path would.
			*path = dir + "/" + *path
		}
	}
	return nil
}

func (p Proxy) validate() error {
	for _, cost := range []float64{p.AgentBudget, p.IterationBudget, p.InputPerMillion, p.OutputPerMillion} {
		if cost < 0 || math.IsNaN(cost) || math.IsInf(cost, 0) {
			return errors.New("invalid proxy price or budget")
		}
	}
	for _, raw := range []string{p.OpenAIURL, p.AnthropicURL} {
		if raw == "" {
			continue
		}
		u, err := url.Parse(raw)
		if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return errors.New("invalid proxy upstream")
		}
		ip, _ := netip.ParseAddr(u.Hostname())
		if u.Scheme != "https" && !(u.Scheme == "http" && ip.IsLoopback()) {
			return errors.New("upstream requires HTTPS or loopback HTTP")
		}
	}
	return nil
}

// Split returns leading daemon flags unchanged so an explicit launch can
// forward the same settings to the child.
func Split(args []string) (prefix, command []string, err error) {
	f := LaunchFlags(&Config{})
	if err := f.Parse(args); err != nil {
		return nil, nil, err
	}
	return args[:len(args)-f.NArg()], f.Args(), nil
}
