// Package agent writes the kdeps workflow that is the loop coding agent: one
// chat with loop: over the file and shell tools. kdeps runs it; loop only
// writes it and starts kdeps.
package agent

import (
	"crypto/rand"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"text/template"
	"time"

	"github.com/kdeps/loop/internal/config"
	"github.com/kdeps/loop/internal/skills"
)

//go:embed templates/*
var templates embed.FS

// Variant is the way requests reach the agent.
type Variant string

const (
	// Terminal is the interactive prompt of kdeps run.
	Terminal Variant = "terminal"
	// Window is an HTTP API on this computer, for the window of loop.
	Window Variant = "window"
)

// Workspace is one folder that the agent works on, with the state that loop
// keeps for it.
type Workspace struct {
	// Dir is the folder of the user, absolute and with symlinks resolved.
	Dir string
	// Name is the kdeps workflow name. kdeps stores conversations under it,
	// so it is different for each folder.
	Name string
	// StateDir holds the written workflows and the state of this folder.
	StateDir string
	// Session is the conversation that the next request continues.
	Session string
}

type state struct {
	Workspace string `json:"workspace"`
	Session   string `json:"session"`
}

// Open gives the workspace of dir, and makes its state in home on first use.
func Open(home, dir string) (*Workspace, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		abs = resolved
	}
	info, err := os.Stat(abs)
	if err != nil {
		return nil, fmt.Errorf("folder %s: %w", dir, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%s is a file: loop works on a folder", dir)
	}
	name := workflowName(abs)
	w := &Workspace{Dir: abs, Name: name, StateDir: filepath.Join(home, "workspaces", strings.TrimPrefix(name, "loop-"))}
	if err := os.MkdirAll(w.StateDir, 0o700); err != nil {
		return nil, err
	}
	var st state
	data, err := os.ReadFile(w.statePath())
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return nil, err
	default:
		// A state file that does not parse is replaced: it holds only the
		// name of the conversation.
		_ = json.Unmarshal(data, &st)
	}
	w.Session = st.Session
	if w.Session == "" {
		return w, w.NewSession()
	}
	// Writing the state again records the folder and the time of this use.
	return w, w.saveState()
}

func (w *Workspace) statePath() string { return filepath.Join(w.StateDir, "state.json") }

// NewSession starts a new conversation and saves its name.
func (w *Workspace) NewSession() error {
	suffix := make([]byte, 3)
	if _, err := rand.Read(suffix); err != nil {
		return err
	}
	w.Session = time.Now().UTC().Format("20060102-150405") + "-" + hex.EncodeToString(suffix)
	return w.saveState()
}

func (w *Workspace) saveState() error {
	data, err := json.MarshalIndent(state{Workspace: w.Dir, Session: w.Session}, "", "  ")
	if err != nil {
		return err
	}
	return writeFile(w.statePath(), append(data, '\n'))
}

// workflowName is loop-<folder>-<hash>: readable, a valid kdeps name, and
// different for two folders with the same last part.
func workflowName(abs string) string {
	sum := sha256.Sum256([]byte(abs))
	var slug strings.Builder
	for _, r := range strings.ToLower(filepath.Base(abs)) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			slug.WriteRune(r)
		case slug.Len() > 0 && !strings.HasSuffix(slug.String(), "-"):
			slug.WriteByte('-')
		}
		if slug.Len() >= 32 {
			break
		}
	}
	base := strings.Trim(slug.String(), "-")
	if base == "" {
		base = "folder"
	}
	return "loop-" + base + "-" + hex.EncodeToString(sum[:4])
}

// Skills are the skills that the agent can use in this folder: those of the
// user, those of the project, and those of the settings.
func (w *Workspace) Skills(cfg config.Config) []skills.Skill {
	home, _ := os.UserHomeDir()
	return skills.Find(skills.Dirs(home, w.Dir, cfg.Skills))
}

// Options are the values of one written workflow.
type Options struct {
	Config config.Config
	// Port is the port of the API, for the Window variant.
	Port int
	// Compact lets a request make the conversation shorter (loop.compact).
	// A kdeps from before that key refuses a workflow that has it.
	Compact bool
}

type values struct {
	Name, Workspace, Session string
	Model, Backend, System   string
	Tools                    []string
	MaxRounds, Port          int
	Memory, Streaming        bool
	Instructions             string
	Thinking                 string
	ContextLength            int
	Judges, Compact          bool
	Skills                   []string
}

// Write writes the workflow of a variant and returns the path of its
// workflow.yaml. It replaces what an earlier run wrote.
func (w *Workspace) Write(variant Variant, opts Options) (string, error) {
	cfg := opts.Config
	v := values{
		Name: w.Name, Workspace: w.Dir, Session: w.Session,
		Model: cfg.Model, Backend: cfg.Backend,
		Tools: cfg.Tools, MaxRounds: cfg.MaxRounds, Port: opts.Port,
		Memory:       cfg.Memory == nil || *cfg.Memory,
		Streaming:    variant == Window,
		Instructions: strings.TrimSpace(cfg.Instructions),
		Thinking:     cfg.Thinking, ContextLength: cfg.ContextLength, Judges: cfg.Judges,
		Skills:  skills.Roots(w.Skills(cfg)),
		Compact: opts.Compact,
	}
	system, err := render("system.txt", v)
	if err != nil {
		return "", err
	}
	v.System = strings.TrimSpace(system)

	dir := filepath.Join(w.StateDir, string(variant))
	if err := os.MkdirAll(filepath.Join(dir, "resources"), 0o700); err != nil {
		return "", err
	}
	workflow, err := render("workflow."+string(variant)+".yaml.tmpl", v)
	if err != nil {
		return "", err
	}
	resource, err := render("agent.yaml.tmpl", v)
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, "workflow.yaml")
	if err := writeFile(path, []byte(workflow)); err != nil {
		return "", err
	}
	return path, writeFile(filepath.Join(dir, "resources", "agent.yaml"), []byte(resource))
}

func render(name string, v values) (string, error) {
	text, err := templates.ReadFile("templates/" + name)
	if err != nil {
		return "", err
	}
	tmpl, err := template.New(name).Funcs(template.FuncMap{
		// A JSON string is a YAML double-quoted scalar, so every value is
		// safe in the file, also one with a colon, a quote or a newline.
		"yaml": func(s string) (string, error) {
			data, err := json.Marshal(s)
			return string(data), err
		},
		"join": strings.Join,
	}).Parse(string(text))
	if err != nil {
		return "", err
	}
	var out strings.Builder
	if err := tmpl.Execute(&out, v); err != nil {
		return "", err
	}
	return out.String(), nil
}

// writeFile replaces path in one step, readable only by the user.
func writeFile(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// Stored is the state that loop keeps for one folder.
type Stored struct {
	// Folder is the folder of the user.
	Folder string
	// StateDir holds the written workflows and the kept conversations.
	StateDir string
	Session  string
	// Used is when loop last wrote the state.
	Used time.Time
	// Gone says that the folder is not there any more.
	Gone bool
}

// List gives every folder that loop has state for in home, the last used first.
func List(home string) []Stored {
	root := filepath.Join(home, "workspaces")
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var stored []Stored
	for _, entry := range entries {
		dir := filepath.Join(root, entry.Name())
		data, err := os.ReadFile(filepath.Join(dir, "state.json"))
		var st state
		if err != nil || json.Unmarshal(data, &st) != nil || st.Workspace == "" {
			continue
		}
		item := Stored{Folder: st.Workspace, StateDir: dir, Session: st.Session}
		if info, err := os.Stat(filepath.Join(dir, "state.json")); err == nil {
			item.Used = info.ModTime()
		}
		if info, err := os.Stat(st.Workspace); err != nil || !info.IsDir() {
			item.Gone = true
		}
		stored = append(stored, item)
	}
	sort.Slice(stored, func(i, j int) bool { return stored[i].Used.After(stored[j].Used) })
	return stored
}
