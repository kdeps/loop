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
				}
				Context struct {
					Prompt   string
					Scenario []struct{ Role, Prompt string }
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
