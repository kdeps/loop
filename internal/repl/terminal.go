package repl

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/chzyer/readline"

	"github.com/kdeps/loop/internal/agent"
	"github.com/kdeps/loop/internal/config"
	"github.com/kdeps/loop/internal/engine"
)

// terminal reads lines with editing, history and completion.
type terminal struct{ rl *readline.Instance }

// NewTerminal gives a line reader on the terminal of the user. It keeps the
// lines of earlier chats in home. Close it when done.
func NewTerminal(home string) (LineReader, io.Closer, error) {
	var items []readline.PrefixCompleterInterface
	for _, name := range CommandNames() {
		items = append(items, readline.PcItem(name))
	}
	rl, err := readline.NewEx(&readline.Config{
		HistoryFile:       filepath.Join(home, "history"),
		HistoryLimit:      2000,
		HistorySearchFold: true,
		AutoComplete:      readline.NewPrefixCompleter(items...),
		InterruptPrompt:   "^C",
		EOFPrompt:         "",
	})
	if err != nil {
		return nil, nil, err
	}
	return &terminal{rl}, rl, nil
}

func (t *terminal) Readline() (string, error) {
	line, err := t.rl.Readline()
	if errors.Is(err, readline.ErrInterrupt) {
		// Ctrl+C on a line with text only drops the text.
		if line != "" {
			return "", nil
		}
		return "", ErrInterrupt
	}
	return line, err
}

func (t *terminal) SetPrompt(prompt string) { t.rl.SetPrompt(prompt) }

// ColorTerminal says that the output is a terminal that shows colors, and
// that the user did not turn them off with NO_COLOR.
func ColorTerminal(file *os.File) bool {
	if os.Getenv("NO_COLOR") != "" || os.Getenv("TERM") == "dumb" {
		return false
	}
	info, err := file.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

// StartKdeps gives the function that starts kdeps for a workspace as an API
// on this computer, and waits until it answers.
func StartKdeps(findKdeps func(config.Config) (string, error)) func(*agent.Workspace, config.Config, func(string)) (Backend, error) {
	return func(ws *agent.Workspace, cfg config.Config, status func(string)) (Backend, error) {
		kdeps, err := findKdeps(cfg)
		if err != nil {
			return nil, err
		}
		port, err := engine.FreePort()
		if err != nil {
			return nil, err
		}
		workflow, err := ws.Write(agent.Window, agent.Options{Config: cfg, Port: port})
		if err != nil {
			return nil, err
		}
		server, err := engine.Start(kdeps, workflow, ws, cfg, port)
		if err != nil {
			return nil, err
		}
		// While kdeps starts, show what it prints after the first second:
		// the first start downloads a model, which takes minutes.
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go func() {
			tick := time.NewTicker(500 * time.Millisecond)
			defer tick.Stop()
			for n := 0; ; n++ {
				select {
				case <-ctx.Done():
					return
				case <-tick.C:
					if line := server.LastLine(); n >= 2 && line != "" {
						status(line)
					}
				}
			}
		}()
		if err := server.Ready(ctx); err != nil {
			server.Stop()
			return nil, err
		}
		return server, nil
	}
}
