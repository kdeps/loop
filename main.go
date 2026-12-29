// loop is a coding agent for the terminal and for a window. The agent is a
// kdeps workflow: one chat with loop: over the file and shell tools. loop
// writes that workflow for the folder you are in and runs kdeps on it.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"github.com/kdeps/loop/internal/agent"
	"github.com/kdeps/loop/internal/config"
	"github.com/kdeps/loop/internal/engine"
	"github.com/kdeps/loop/internal/repl"
	"github.com/kdeps/loop/internal/window"
)

// version is set by the release build.
var version = "dev"

const usage = `loop is a coding agent. It works on the files of the folder you start it in.

Usage:
  loop [flags]                 chat with the agent in this terminal
  loop [flags] "a request"     run one request, print the answer and leave
  echo "a request" | loop      the same, from a pipe: each line is one request
  loop window [flags] [folder] open the agent in a window
  loop doctor                  check that loop can run
  loop workspaces              list the folders that loop has worked on, with
                               the place of the workflow and chats of each
  loop version                 print the version

Flags:
  -C, --dir folder      work on this folder in place of the current one
      --model name      model, as kdeps names it (default auto: kdeps chooses)
      --backend name    kdeps backend, such as ollama, anthropic or openai
      --mode mode       what the agent may do without asking:
                        read-only, ask (asks before each change),
                        workspace-write (default) or full
      --max-rounds n    model calls for one request (default 40)
      --new             start a new conversation in place of the last one
      --resume          pick an earlier conversation of this folder to continue
      --kdeps path      the kdeps program to use
      --plain           use the prompt of kdeps in place of the one of loop
      --verbose         show the step logs of kdeps

Flags of loop window:
      --port n          port of the page (default: a free one)
      --no-open         print the address and open no window
      --stay            keep running after the window closes

In the chat, /help lists the commands, such as /model, /session and
/permission. Ctrl+C stops an answer and Ctrl+D leaves.

loop writes nothing into your folder. The workflow that kdeps runs and your
conversations are under %s

Settings: %s
The agent runs with kdeps: https://github.com/kdeps/kdeps
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

type flags struct {
	dir, model, backend, mode, kdeps string
	maxRounds, port                  int
	fresh, verbose, noOpen, stay     bool
	plain, resume                    bool
}

func run(args []string, stdin *os.File, stdout, stderr io.Writer) int {
	home, err := config.Home()
	if err != nil {
		return fail(stderr, err)
	}
	if err := os.MkdirAll(home, 0o700); err != nil {
		return fail(stderr, err)
	}

	command := ""
	if len(args) > 0 {
		switch args[0] {
		case "window", "ui", "doctor", "workspaces", "version", "help":
			command, args = args[0], args[1:]
		}
	}
	// The window client for Windows is the same program under another name,
	// built without a console. Started with no arguments, it opens the window.
	doubleClick := command == "" && len(args) == 0 && windowProgram(os.Args[0])
	if doubleClick {
		command = "window"
		// A program with no console has nowhere to print: keep what it says.
		if file, err := os.OpenFile(filepath.Join(home, "window.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600); err == nil {
			defer file.Close()
			stderr = file
		}
	}

	var f flags
	fs := flag.NewFlagSet("loop", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&f.dir, "dir", "", "")
	fs.StringVar(&f.dir, "C", "", "")
	fs.StringVar(&f.model, "model", "", "")
	fs.StringVar(&f.backend, "backend", "", "")
	fs.StringVar(&f.mode, "mode", "", "")
	fs.StringVar(&f.kdeps, "kdeps", "", "")
	fs.IntVar(&f.maxRounds, "max-rounds", 0, "")
	fs.IntVar(&f.port, "port", 0, "")
	fs.BoolVar(&f.fresh, "new", false, "")
	fs.BoolVar(&f.verbose, "verbose", false, "")
	fs.BoolVar(&f.plain, "plain", false, "")
	fs.BoolVar(&f.resume, "resume", false, "")
	fs.BoolVar(&f.noOpen, "no-open", false, "")
	fs.BoolVar(&f.stay, "stay", false, "")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprintf(stdout, usage, filepath.Join(home, "workspaces"), config.Path(home))
			return 0
		}
		fmt.Fprintf(stderr, "loop: %v\nRun loop help for the flags.\n", err)
		return 2
	}
	rest := fs.Args()

	switch command {
	case "help":
		fmt.Fprintf(stdout, usage, filepath.Join(home, "workspaces"), config.Path(home))
		return 0
	case "version":
		fmt.Fprintln(stdout, "loop", version)
		return 0
	case "workspaces":
		return workspaces(stdout, home)
	}

	cfg, err := config.Load(home)
	if err != nil {
		return fail(stderr, err)
	}
	if f.model != "" {
		cfg.Model = f.model
	}
	if f.backend != "" {
		cfg.Backend = f.backend
	}
	if f.mode != "" {
		cfg.Mode = f.mode
	}
	if f.kdeps != "" {
		cfg.Kdeps = f.kdeps
	}
	if f.maxRounds != 0 {
		cfg.MaxRounds = f.maxRounds
	}
	if err := cfg.Validate(); err != nil {
		return fail(stderr, err)
	}

	dir := f.dir
	if command == "window" && len(rest) > 0 {
		if dir != "" || len(rest) > 1 {
			return fail(stderr, errors.New("name one folder"))
		}
		dir, rest = rest[0], nil
	}
	if dir == "" && doubleClick {
		// A double click starts the program in its own folder, which is not
		// a project: open the last folder, or the home folder the first time.
		if dir = window.LastFolder(home); dir == "" {
			dir, _ = os.UserHomeDir()
		}
	}
	if dir == "" {
		if dir, err = os.Getwd(); err != nil {
			return fail(stderr, err)
		}
	}

	// SIGHUP comes when the terminal of loop closes.
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGHUP)
	defer stop()

	switch command {
	case "doctor":
		return doctor(ctx, stdout, home, dir, cfg)
	case "window":
		return openWindow(ctx, stderr, home, dir, cfg, f)
	}

	kdeps, err := engine.Find(cfg)
	if err != nil {
		return fail(stderr, err)
	}
	ws, err := agent.Open(home, dir)
	if err != nil {
		return fail(stderr, err)
	}
	if f.fresh {
		if err := ws.NewSession(); err != nil {
			return fail(stderr, err)
		}
	}
	workflow, err := ws.Write(agent.Terminal, agent.Options{Config: cfg})
	if err != nil {
		return fail(stderr, err)
	}

	var code int
	switch {
	case len(rest) > 0:
		// One request is one line for kdeps.
		request := strings.Join(strings.Fields(strings.Join(rest, " ")), " ") + "\n"
		code, err = engine.Ask(ctx, kdeps, workflow, ws, cfg, strings.NewReader(request), stdout, stderr, f.verbose)
	case !terminal(stdin):
		code, err = engine.Ask(ctx, kdeps, workflow, ws, cfg, stdin, stdout, stderr, f.verbose)
	default:
		if cfg.Mode == config.ModeFull {
			fmt.Fprintln(stderr, "The agent can change files outside this folder and run any command without asking (--mode full).")
		}
		fmt.Fprintf(stderr, "loop %s  %s  model %s  %s\n", version, ws.Dir, cfg.Model, cfg.Mode)
		if f.plain {
			fmt.Fprintln(stderr)
			code, err = engine.Chat(ctx, kdeps, workflow, ws, cfg, f.verbose)
			break
		}
		code, err = chat(ctx, home, ws, cfg, stdout, f.resume)
	}
	if err != nil {
		return fail(stderr, err)
	}
	return code
}

func openWindow(ctx context.Context, stderr io.Writer, home, dir string, cfg config.Config, f flags) int {
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt)
	defer stop()
	opts := window.Options{
		Home: home, Dir: dir, Config: cfg, Version: version,
		Port: f.port, Stay: f.stay || f.noOpen, Log: stderr,
		FindKdeps: func() (string, error) { return engine.Find(cfg) },
	}
	if !f.noOpen {
		opts.Open = window.OpenWindow
	}
	if err := window.Run(ctx, opts); err != nil {
		return fail(stderr, err)
	}
	return 0
}

// chat runs the prompt of loop on the terminal.
func chat(ctx context.Context, home string, ws *agent.Workspace, cfg config.Config, stdout io.Writer, resume bool) (int, error) {
	var words []string
	for _, skill := range ws.Skills(cfg) {
		words = append(words, "/"+skill.Name)
	}
	in, closer, err := repl.NewTerminal(home, ws, words...)
	if err != nil {
		return 1, err
	}
	defer closer.Close()
	// The prompt waits for a key, so a signal that ends loop cannot go
	// through it: give the terminal back and stop kdeps from here.
	finished := make(chan struct{})
	defer close(finished)
	go func() {
		select {
		case <-ctx.Done():
			closer.Close()
			engine.StopAll()
			os.Exit(143)
		case <-finished:
		}
	}()
	err = repl.Run(repl.Options{
		Home: home, Workspace: ws, Config: cfg, Version: version,
		Start: repl.StartKdeps(engine.Find),
		In:    in, Out: stdout,
		Style:  repl.Style{Color: repl.ColorTerminal(os.Stdout)},
		Bell:   os.Getenv("LOOP_NOTIFY") != "off",
		Models: repl.KdepsModels(func() (string, error) { return engine.Find(cfg) }),
		Resume: resume,
	})
	if err != nil {
		return 1, err
	}
	return 0, nil
}

// workspaces lists the folders that loop has state for.
func workspaces(out io.Writer, home string) int {
	stored := agent.List(home)
	if len(stored) == 0 {
		fmt.Fprintf(out, "loop has not worked on a folder yet. It keeps its files under %s\n", filepath.Join(home, "workspaces"))
		return 0
	}
	for _, item := range stored {
		note := ""
		if item.Gone {
			note = "  (the folder is gone)"
		}
		fmt.Fprintf(out, "%s%s\n  kept in    %s\n  last used  %s\n", item.Folder, note, item.StateDir, item.Used.Local().Format("2006-01-02 15:04"))
	}
	fmt.Fprintln(out, "\nEach has the workflow that kdeps runs (terminal/, window/) and the chats (transcripts/).")
	return 0
}

// doctor says what loop would use, and what is missing.
func doctor(ctx context.Context, out io.Writer, home, dir string, cfg config.Config) int {
	fmt.Fprintf(out, "loop      %s (%s/%s)\n", version, runtime.GOOS, runtime.GOARCH)
	fmt.Fprintf(out, "settings  %s", config.Path(home))
	if _, err := os.Stat(config.Path(home)); err != nil {
		fmt.Fprint(out, " (not there: loop uses its defaults)")
	}
	fmt.Fprintf(out, "\nmodel     %s", cfg.Model)
	if cfg.Backend != "" {
		fmt.Fprintf(out, " on %s", cfg.Backend)
	}
	fmt.Fprintf(out, "\nmode      %s\ntools     %s\n", cfg.Mode, strings.Join(cfg.Tools, ", "))
	if ws, err := agent.Open(home, dir); err == nil {
		fmt.Fprintf(out, "folder    %s\nkept in   %s\n", ws.Dir, ws.StateDir)
	}
	kdeps, err := engine.Find(cfg)
	if err != nil {
		fmt.Fprintf(out, "kdeps     not found\n\n%v\n", err)
		return 1
	}
	got := engine.Version(ctx, kdeps)
	if got == "" {
		fmt.Fprintf(out, "kdeps     %s does not answer --version\n", kdeps)
		return 1
	}
	fmt.Fprintf(out, "kdeps     %s (%s)\n\nloop can run. For the models and keys of kdeps, run: kdeps doctor\n", kdeps, got)
	return 0
}

// windowProgram says that the program is the window client by its name,
// such as loop-window.exe.
func windowProgram(path string) bool {
	return strings.Contains(strings.ToLower(filepath.Base(path)), "window")
}

// terminal says that a person types into file.
func terminal(file *os.File) bool {
	info, err := file.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

func fail(stderr io.Writer, err error) int {
	fmt.Fprintf(stderr, "loop: %v\n", err)
	return 1
}
