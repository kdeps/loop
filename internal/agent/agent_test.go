package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/kdeps/loop/internal/config"
)

func TestOpenKeepsTheSession(t *testing.T) {
	home, dir := t.TempDir(), t.TempDir()
	first, err := Open(home, dir)
	if err != nil {
		t.Fatal(err)
	}
	second, err := Open(home, dir)
	if err != nil {
		t.Fatal(err)
	}
	if first.Session == "" || first.Session != second.Session {
		t.Fatalf("sessions differ: %q, %q", first.Session, second.Session)
	}
	if err := second.NewSession(); err != nil {
		t.Fatal(err)
	}
	third, _ := Open(home, dir)
	if third.Session == first.Session || third.Session != second.Session {
		t.Fatalf("NewSession was not saved: %q, %q", first.Session, third.Session)
	}
}

func TestOpenRefusesAFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "a.txt")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(t.TempDir(), file); err == nil {
		t.Fatal("want an error for a file")
	}
}

func TestWorkflowNameIsDifferentForEachFolder(t *testing.T) {
	a, b := workflowName("/a/My Project!"), workflowName("/b/My Project!")
	if a == b {
		t.Fatalf("same name for two folders: %s", a)
	}
	if !strings.HasPrefix(a, "loop-my-project-") {
		t.Fatalf("unexpected name %s", a)
	}
	if got := workflowName("/"); !strings.HasPrefix(got, "loop-folder-") {
		t.Fatalf("unexpected name for the root: %s", got)
	}
}

func TestWriteGivesValidYAML(t *testing.T) {
	// A folder name with YAML syntax in it must not break the files.
	dir := filepath.Join(t.TempDir(), `it's: "odd" #1`)
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Skip("the file system refuses the name")
	}
	ws, err := Open(t.TempDir(), dir)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Backend = "ollama"
	cfg.Instructions = "Use tabs.\nLine: two"
	cfg.Thinking, cfg.ContextLength, cfg.Judges = "high", 16384, true
	for _, variant := range []Variant{Terminal, Window} {
		path, err := ws.Write(variant, Options{Config: cfg, Port: 4242})
		if err != nil {
			t.Fatal(err)
		}
		var workflow struct {
			Metadata struct{ Name, TargetActionID string }
			Deploy   struct {
				Input     struct{ Sources []string }
				APIServer struct {
					HostIP  string `yaml:"hostIp"`
					PortNum int    `yaml:"portNum"`
				} `yaml:"apiServer"`
			}
			Repl struct {
				SessionID string `yaml:"sessionId"`
			}
		}
		readYAML(t, path, &workflow)
		if workflow.Metadata.Name != ws.Name {
			t.Errorf("%s: name %q", variant, workflow.Metadata.Name)
		}
		switch variant {
		case Terminal:
			if len(workflow.Deploy.Input.Sources) != 1 || workflow.Repl.SessionID != ws.Session {
				t.Errorf("terminal: %+v", workflow)
			}
		case Window:
			if workflow.Deploy.APIServer.HostIP != "127.0.0.1" || workflow.Deploy.APIServer.PortNum != 4242 {
				t.Errorf("window: the API must listen on this computer only: %+v", workflow.Deploy.APIServer)
			}
		}

		var resource struct {
			Chat struct {
				Model struct {
					Name, Backend string
					Streaming     bool
					Thinking      struct{ Mode string }
				}
				Guardrails struct{ Judges string }
				Context    struct {
					Prompt        string
					ContextLength int `yaml:"contextLength"`
					Scenario      []struct{ Role, Prompt string }
				}
				Loop struct {
					Tools     []string
					MaxRounds int `yaml:"maxRounds"`
					Session   string
					Memory    bool
				}
			}
		}
		readYAML(t, filepath.Join(filepath.Dir(path), "resources", "agent.yaml"), &resource)
		chat := resource.Chat
		if chat.Model.Name != "auto" || chat.Model.Backend != "ollama" || chat.Model.Streaming != (variant == Window) {
			t.Errorf("%s: model %+v", variant, chat.Model)
		}
		if chat.Context.Prompt != "{{ get('message') }}" || chat.Loop.Session != "{{ get('session') }}" {
			t.Errorf("%s: prompt %q, session %q", variant, chat.Context.Prompt, chat.Loop.Session)
		}
		if len(chat.Loop.Tools) != len(cfg.Tools) || chat.Loop.MaxRounds != cfg.MaxRounds || !chat.Loop.Memory {
			t.Errorf("%s: loop %+v", variant, chat.Loop)
		}
		if chat.Model.Thinking.Mode != "high" || chat.Context.ContextLength != 16384 || chat.Guardrails.Judges != "auto" {
			t.Errorf("%s: thinking %q, context %d, judges %q", variant, chat.Model.Thinking.Mode, chat.Context.ContextLength, chat.Guardrails.Judges)
		}
		system := chat.Context.Scenario[0].Prompt
		if !strings.Contains(system, ws.Dir) || !strings.Contains(system, "Line: two") {
			t.Errorf("%s: system prompt lacks the folder or the instructions:\n%s", variant, system)
		}
	}
}

func readYAML(t *testing.T, path string, into any) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal(data, into); err != nil {
		t.Fatalf("%s is not valid YAML: %v\n%s", path, err, data)
	}
}

func TestNothingIsWrittenInTheFolderOfTheUser(t *testing.T) {
	home, dir := t.TempDir(), t.TempDir()
	ws, err := Open(home, dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, variant := range []Variant{Terminal, Window} {
		path, err := ws.Write(variant, Options{Config: config.Default(), Port: 4242})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(path, home) {
			t.Errorf("%s: the workflow is at %s, outside the folder of loop", variant, path)
		}
	}
	ws.AppendTurn(Turn{Message: "hi", Answer: "hello"})
	if err := ws.NewSession(); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("loop wrote %d files into the folder of the user, the first is %s", len(entries), entries[0].Name())
	}
}

func TestListNamesTheFolderOfEachStoredWorkflow(t *testing.T) {
	home, a, b := t.TempDir(), t.TempDir(), t.TempDir()
	first, _ := Open(home, a)
	if _, err := Open(home, b); err != nil {
		t.Fatal(err)
	}
	stored := List(home)
	if len(stored) != 2 {
		t.Fatalf("want 2 folders, got %+v", stored)
	}
	found := false
	for _, item := range stored {
		if item.Folder == first.Dir && item.StateDir == first.StateDir && item.Session == first.Session && !item.Gone {
			found = true
		}
	}
	if !found {
		t.Errorf("the list lacks %s: %+v", first.Dir, stored)
	}
	os.RemoveAll(b)
	gone := 0
	for _, item := range List(home) {
		if item.Gone {
			gone++
		}
	}
	if gone != 1 {
		t.Errorf("a removed folder must be marked, got %d", gone)
	}
}

func TestWriteSkills(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	dir := t.TempDir()
	ws, err := Open(t.TempDir(), dir)
	if err != nil {
		t.Fatal(err)
	}
	read := func() string {
		path, err := ws.Write(Terminal, Options{Config: config.Default()})
		if err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(filepath.Join(filepath.Dir(path), "resources", "agent.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	// kdeps refuses a place with no skills, so loop names none.
	if text := read(); strings.Contains(text, "skills:") {
		t.Errorf("skills without a skill:\n%s", text)
	}
	root := filepath.Join(dir, ".kdeps", "skills")
	if err := os.MkdirAll(filepath.Join(root, "review"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "review", "SKILL.md"), []byte("Check errors.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	text := read()
	var doc struct {
		Chat struct {
			Tools struct {
				Skills []string `yaml:"skills"`
			} `yaml:"tools"`
		} `yaml:"chat"`
	}
	if err := yaml.Unmarshal([]byte(text), &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Chat.Tools.Skills) != 1 || doc.Chat.Tools.Skills[0] != ws.Skills(config.Default())[0].Root {
		t.Errorf("skills %q in:\n%s", doc.Chat.Tools.Skills, text)
	}
}

func TestWriteCompact(t *testing.T) {
	ws, err := Open(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, compact := range []bool{false, true} {
		path, err := ws.Write(Window, Options{Config: config.Default(), Port: 4242, Compact: compact})
		if err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(filepath.Join(filepath.Dir(path), "resources", "agent.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		var resource struct {
			Chat struct {
				Loop map[string]any
			}
		}
		if err := yaml.Unmarshal(data, &resource); err != nil {
			t.Fatal(err)
		}
		// An older kdeps refuses the key, so it is there only when asked for.
		got, has := resource.Chat.Loop["compact"]
		if has != compact || (compact && got != "{{ get('compact') }}") {
			t.Errorf("compact %v: loop.compact is %v (%v)", compact, got, has)
		}
	}
}
