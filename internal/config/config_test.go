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
