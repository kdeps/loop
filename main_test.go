package main

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func runLoop(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	t.Setenv("LOOP_HOME", t.TempDir())
	var stdout, stderr bytes.Buffer
	code := run(args, os.Stdin, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestVersionAndHelp(t *testing.T) {
	if code, out, _ := runLoop(t, "version"); code != 0 || out != "loop dev\n" {
		t.Errorf("version: %d %q", code, out)
	}
	for _, arg := range []string{"help", "--help", "-h"} {
		if code, out, _ := runLoop(t, arg); code != 0 || !strings.Contains(out, "loop window") {
			t.Errorf("%s: %d", arg, code)
		}
	}
}

func TestMistakesAreNamed(t *testing.T) {
	if code, _, errs := runLoop(t, "--nope"); code != 2 || !strings.Contains(errs, "nope") {
		t.Errorf("unknown flag: %d %q", code, errs)
	}
	if code, _, errs := runLoop(t, "--mode", "yolo", "hi"); code != 1 || !strings.Contains(errs, "read-only") {
		t.Errorf("bad mode: %d %q", code, errs)
	}
	if code, _, errs := runLoop(t, "window", "--mode", "ask", "--no-open"); code != 1 || !strings.Contains(errs, "terminal") {
		t.Errorf("window with ask: %d %q", code, errs)
	}
	if code, _, errs := runLoop(t, "--dir", "/no/such/folder", "--kdeps", os.Args[0], "hi"); code != 1 || !strings.Contains(errs, "/no/such/folder") {
		t.Errorf("missing folder: %d %q", code, errs)
	}
}

func TestMissingKdepsGetsTheInstallCommand(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	if code, _, errs := runLoop(t, "hi"); code != 1 || !strings.Contains(errs, "kdeps is not installed") {
		t.Errorf("%d %q", code, errs)
	}
}

func TestWindowProgramName(t *testing.T) {
	if !windowProgram("loop-window.exe") || !windowProgram("/opt/loop-window") {
		t.Error("loop-window is the window client")
	}
	if windowProgram("/usr/local/bin/loop") {
		t.Error("loop is not the window client")
	}
}
