package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadDefaultsWithoutFile(t *testing.T) {
	cfg, err := Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Model != "auto" || cfg.Mode != ModeWrite || len(cfg.Tools) == 0 || !*cfg.Memory {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
}

func TestLoadFileThenEnv(t *testing.T) {
	home := t.TempDir()
	file := "model: qwen3\nmode: full\ntools: [read_file]\nmemory: false\n"
	if err := os.WriteFile(filepath.Join(home, "config.yaml"), []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LOOP_MODEL", "from-env")
	cfg, err := Load(home)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Model != "from-env" || cfg.Mode != ModeFull || len(cfg.Tools) != 1 || *cfg.Memory {
		t.Fatalf("unexpected config: %+v", cfg)
	}
	if cfg.MaxRounds != Default().MaxRounds {
		t.Fatalf("a key that the file leaves out keeps its default, got %d", cfg.MaxRounds)
	}
}

func TestLoadRefusesMistakes(t *testing.T) {
	for name, file := range map[string]string{
		"unknown key": "modle: x\n",
		"bad mode":    "mode: yolo\n",
		"bad tool":    "tools: ['rm -rf']\n",
		"few rounds":  "maxRounds: 1\n",
	} {
		home := t.TempDir()
		if err := os.WriteFile(filepath.Join(home, "config.yaml"), []byte(file), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(home); err == nil {
			t.Errorf("%s: want an error", name)
		} else if name == "unknown key" && !strings.Contains(err.Error(), "modle") {
			t.Errorf("%s: the error does not name the key: %v", name, err)
		}
	}
}

func TestEmptyFileIsDefaults(t *testing.T) {
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "config.yaml"), []byte("# nothing yet\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(home); err != nil {
		t.Fatal(err)
	}
}

func TestSetKeepsTheRestOfTheFile(t *testing.T) {
	home := t.TempDir()
	if err := Set(home, "model", "first"); err != nil {
		t.Fatal(err)
	}
	file := "# my settings\nmodel: first # the model\ntools: [read_file]\n"
	if err := os.WriteFile(Path(home), []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Set(home, "model", "second"); err != nil {
		t.Fatal(err)
	}
	if err := Set(home, "mode", "read-only"); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(Path(home))
	for _, want := range []string{"# my settings", "model: second # the model", "tools: [read_file]", "mode: read-only"} {
		if !strings.Contains(string(data), want) {
			t.Errorf("the file lacks %q:\n%s", want, data)
		}
	}
	cfg, err := Load(home)
	if err != nil || cfg.Model != "second" || cfg.Mode != ModeReadOnly {
		t.Errorf("load: %+v %v", cfg, err)
	}
}
