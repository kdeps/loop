// Package config reads the settings of loop: a file of the user, then the
// environment, then the flags of one run.
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// Permission modes of kdeps that loop offers.
const (
	ModeReadOnly = "read-only"
	ModeWrite    = "workspace-write"
	ModeAsk      = "ask"
	ModeFull     = "danger-full-access"
)

// Modes lists the permission modes, the most careful first.
func Modes() []string { return []string{ModeReadOnly, ModeAsk, ModeWrite, ModeFull} }

// ThinkingModes are the values of thinking.
func ThinkingModes() []string {
	return []string{"none", "minimal", "low", "medium", "high", "xhigh", "auto"}
}

// DefaultTools are the built-in kdeps tools that the agent gets.
func DefaultTools() []string {
	return []string{"read_file", "edit_file", "write_file", "list_files", "search_local", "bash_exec"}
}

// Config is what one run of loop uses.
type Config struct {
	// Model is the chat model, as kdeps names it. "auto" lets kdeps choose
	// from the models of this computer.
	Model string `yaml:"model"`
	// Backend is the kdeps backend, such as ollama or anthropic. Empty uses
	// the backend of ~/.kdeps/config.yaml.
	Backend string `yaml:"backend"`
	// Mode is the permission mode for tool calls.
	Mode string `yaml:"mode"`
	// Tools are the built-in tools that the model can call.
	Tools []string `yaml:"tools"`
	// MaxRounds is the number of model calls for one request.
	MaxRounds int `yaml:"maxRounds"`
	// Memory keeps facts about a folder for later conversations.
	Memory *bool `yaml:"memory"`
	// Instructions go to the model with each request.
	Instructions string `yaml:"instructions"`
	// Thinking is how much the model reasons before it answers: none,
	// minimal, low, medium, high, xhigh or auto. Empty leaves it to kdeps.
	Thinking string `yaml:"thinking"`
	// ContextLength is the context of the model in tokens. 0 leaves it to kdeps.
	ContextLength int `yaml:"contextLength"`
	// Judges lets kdeps pick judges that review each answer before it shows.
	Judges bool `yaml:"judges"`
	// Plan makes the agent write a plan for each request before it does
	// the work.
	Plan bool `yaml:"plan"`
	// Skills are more places with skills, next to ~/.kdeps/skills,
	// ~/.agents/skills and the .kdeps/skills of a project: a folder of
	// skills, or one skill file.
	Skills []string `yaml:"skills"`
	// Kdeps is the path of the kdeps program. Empty looks on PATH.
	Kdeps string `yaml:"kdeps"`
}

// Default is the configuration with no file, no variable and no flag.
func Default() Config {
	memory := true
	return Config{
		Model:     "auto",
		Mode:      ModeWrite,
		Tools:     DefaultTools(),
		MaxRounds: 40,
		Memory:    &memory,
	}
}

// Home is the folder where loop keeps its settings and the state of each
// workspace: LOOP_HOME, or loop under the configuration folder of the user.
func Home() (string, error) {
	if dir := os.Getenv("LOOP_HOME"); dir != "" {
		return filepath.Abs(dir)
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("find the settings folder: %w", err)
	}
	return filepath.Join(base, "loop"), nil
}

// Path is the settings file in home.
func Path(home string) string { return filepath.Join(home, "config.yaml") }

// Load reads the settings file in home over the defaults, then the LOOP_*
// variables. A missing file is not an error.
func Load(home string) (Config, error) {
	cfg := Default()
	data, err := os.ReadFile(Path(home))
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return cfg, err
	default:
		dec := yaml.NewDecoder(strings.NewReader(string(data)))
		dec.KnownFields(true)
		if err := dec.Decode(&cfg); err != nil && err.Error() != "EOF" {
			return cfg, fmt.Errorf("%s: %w", Path(home), err)
		}
	}
	if err := cfg.applyEnv(os.Getenv); err != nil {
		return cfg, err
	}
	return cfg, cfg.Validate()
}

func (c *Config) applyEnv(getenv func(string) string) error {
	if v := getenv("LOOP_MODEL"); v != "" {
		c.Model = v
	}
	if v := getenv("LOOP_BACKEND"); v != "" {
		c.Backend = v
	}
	if v := getenv("LOOP_MODE"); v != "" {
		c.Mode = v
	}
	if v := getenv("LOOP_KDEPS"); v != "" {
		c.Kdeps = v
	}
	if v := getenv("LOOP_MAX_ROUNDS"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return fmt.Errorf("LOOP_MAX_ROUNDS: %q is not a number", v)
		}
		c.MaxRounds = n
	}
	return nil
}

// NormalMode gives the kdeps name of a permission mode. "full" and "write"
// are short forms.
func NormalMode(mode string) string {
	switch mode {
	case "full":
		return ModeFull
	case "write":
		return ModeWrite
	}
	return mode
}

// Validate says what is wrong with the configuration.
func (c *Config) Validate() error {
	c.Mode = NormalMode(c.Mode)
	if !slices.Contains(Modes(), c.Mode) {
		return fmt.Errorf("mode %q: use one of %s", c.Mode, strings.Join(Modes(), ", "))
	}
	if strings.TrimSpace(c.Model) == "" {
		return errors.New("model is empty: name a model, or use auto")
	}
	if c.MaxRounds < 2 {
		return fmt.Errorf("maxRounds %d: the agent needs 2 or more model calls for a request", c.MaxRounds)
	}
	if c.Thinking != "" && !slices.Contains(ThinkingModes(), c.Thinking) {
		return fmt.Errorf("thinking %q: use one of %s", c.Thinking, strings.Join(ThinkingModes(), ", "))
	}
	if c.ContextLength != 0 && c.ContextLength < 2048 {
		return fmt.Errorf("contextLength %d: the agent needs 2048 tokens or more", c.ContextLength)
	}
	for _, tool := range c.Tools {
		if !toolName(tool) {
			return fmt.Errorf("tool %q: a tool name has only letters, digits, - and _", tool)
		}
	}
	return nil
}

func toolName(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		ok := r == '_' || r == '-' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
		if !ok {
			return false
		}
	}
	return true
}
