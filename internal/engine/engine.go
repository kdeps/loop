// Package engine starts kdeps, the program that runs the agent.
package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strings"

	"github.com/kdeps/loop/internal/agent"
	"github.com/kdeps/loop/internal/config"
)

// ErrNoKdeps says that kdeps is not installed.
var ErrNoKdeps = errors.New("kdeps is not installed")

// Find gives the path of the kdeps program: the one that the configuration
// names, or the one on PATH.
func Find(cfg config.Config) (string, error) {
	if cfg.Kdeps != "" {
		path, err := exec.LookPath(cfg.Kdeps)
		if err != nil {
			return "", fmt.Errorf("kdeps at %s: %w", cfg.Kdeps, err)
		}
		return path, nil
	}
	path, err := exec.LookPath("kdeps")
	if err != nil {
		return "", fmt.Errorf("%w\n%s", ErrNoKdeps, InstallHint(runtime.GOOS))
	}
	return path, nil
}

// InstallHint says how to install kdeps on an operating system.
func InstallHint(goos string) string {
	if goos == "windows" {
		return "loop runs its agent with kdeps. Install it in PowerShell, then start loop again:\n" +
			"  irm https://raw.githubusercontent.com/kdeps/kdeps/main/install.ps1 | iex"
	}
	return "loop runs its agent with kdeps. Install it, then start loop again:\n" +
		"  brew install kdeps/tap/kdeps\n" +
		"  curl -LsSf https://raw.githubusercontent.com/kdeps/kdeps/main/install.sh | sh"
}

// Version is the first line of kdeps --version, or "" when kdeps does not answer.
func Version(ctx context.Context, bin string) string {
	cmd := exec.CommandContext(ctx, bin, "--version")
	hideWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	line, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
	return strings.TrimSpace(line)
}

// Env is the environment of kdeps for a workspace: the one of loop, with the
// folder that the file tools stay in and the permission mode. extra has
// more NAME=value pairs.
func Env(ws *agent.Workspace, cfg config.Config, extra ...string) []string {
	env := os.Environ()
	env = append(env,
		"KDEPS_WORKSPACE_ROOT="+ws.Dir,
		"KDEPS_PERMISSION_MODE="+cfg.Mode,
	)
	return append(env, extra...)
}

// command is kdeps run on a written workflow, with the workspace as its
// working directory.
func command(ctx context.Context, bin, workflow string, ws *agent.Workspace, cfg config.Config, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, bin, append([]string{"run", workflow}, args...)...)
	cmd.Dir = ws.Dir
	cmd.Env = Env(ws, cfg)
	return cmd
}

// Chat runs the agent at the terminal of the user until they leave. kdeps
// owns the terminal: the prompt, the answer as the model writes it, a line
// for each tool call, and Ctrl+C. It returns the exit code of kdeps.
func Chat(ctx context.Context, bin, workflow string, ws *agent.Workspace, cfg config.Config, verbose bool) (int, error) {
	var args []string
	if verbose {
		args = append(args, "--verbose")
	}
	cmd := command(ctx, bin, workflow, ws, cfg, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr

	// Ctrl+C goes to kdeps too, which stops the answer and keeps the chat.
	// loop takes the signal and does nothing, so that it does not leave
	// before kdeps does.
	interrupts := make(chan os.Signal, 1)
	signal.Notify(interrupts, os.Interrupt)
	defer signal.Stop(interrupts)

	return exitCode(cmd.Run())
}

// Ask sends the lines of input to the agent, one request for each line, and
// writes only the answers to stdout. The progress of kdeps goes to stderr
// with verbose, and otherwise only when kdeps fails.
func Ask(ctx context.Context, bin, workflow string, ws *agent.Workspace, cfg config.Config,
	input io.Reader, stdout, stderr io.Writer, verbose bool) (int, error) {
	cmd := command(ctx, bin, workflow, ws, cfg)
	cmd.Stdin, cmd.Stdout = input, stdout
	var progress bytes.Buffer
	if verbose {
		cmd.Stderr = stderr
	} else {
		cmd.Stderr = &progress
	}
	hideWindow(cmd)
	code, err := exitCode(cmd.Run())
	if code != 0 && !verbose {
		_, _ = stderr.Write(lastErrors(progress.Bytes()))
		if bytes.Contains(progress.Bytes(), []byte("no model configured")) {
			_, _ = io.WriteString(stderr, "Name a model, such as: loop --model ministral3 (a local model, which kdeps downloads the first time)\n")
		}
	}
	if code == 0 && bytes.Contains(progress.Bytes(), []byte("runs on pybot")) {
		_, _ = io.WriteString(stderr, NoModelNote+"\n")
	}
	return code, err
}

// NoModelNote tells the user that the answer is not from a real model.
const NoModelNote = "No model is set, so this answer is from PyBot, the rule-based chatbot of kdeps. It cannot read or change files.\n" +
	"Name a model, such as: loop --model qwen3.5:4b (a local model that calls tools; kdeps downloads 3.9 GB the first time).\n" +
	"A cloud model works by its name too, with its key in the settings of kdeps."

// lastErrors is what kdeps said about a failure: from the first line that
// starts with "Error" on, or the last lines when there is none.
func lastErrors(progress []byte) []byte {
	lines := strings.Split(strings.TrimRight(string(progress), "\n"), "\n")
	for i, line := range lines {
		if strings.HasPrefix(line, "Error") {
			return []byte(strings.Join(lines[i:], "\n") + "\n")
		}
	}
	if len(lines) > 15 {
		lines = lines[len(lines)-15:]
	}
	return []byte(strings.Join(lines, "\n") + "\n")
}

// exitCode turns the result of a finished command into its exit code. An
// error is left only when the command did not run.
func exitCode(err error) (int, error) {
	if err == nil {
		return 0, nil
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode(), nil
	}
	return 1, err
}

// Output runs kdeps with arguments and gives what it prints.
func Output(ctx context.Context, bin string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, bin, args...)
	hideWindow(cmd)
	out, err := cmd.Output()
	return string(out), err
}
