package repl

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/chzyer/readline"

	"github.com/kdeps/loop/internal/agent"
	"github.com/kdeps/loop/internal/config"
	"github.com/kdeps/loop/internal/engine"
)

// terminal reads lines with editing, history and completion.
type terminal struct {
	rl *readline.Instance
	// pastes says that the terminal marks pasted text for loop.
	pastes bool
}

// NewTerminal gives a line reader on the terminal of the user. It keeps the
// lines of earlier chats in home, and the text of a large paste in the
// state of the workspace. words are more words that Tab completes, such as
// the names of skills. Close it when done.
func NewTerminal(home string, ws *agent.Workspace, words ...string) (LineReader, io.Closer, error) {
	var items []readline.PrefixCompleterInterface
	for _, name := range append(CommandNames(), words...) {
		items = append(items, readline.PcItem(name))
	}
	cfg := &readline.Config{
		HistoryFile:       filepath.Join(home, "history"),
		HistoryLimit:      2000,
		HistorySearchFold: true,
		AutoComplete:      readline.NewPrefixCompleter(items...),
		InterruptPrompt:   "^C",
		EOFPrompt:         "",
	}
	// The line editor reads the keys of a Windows console in its own way,
	// so loop takes pastes out of the keys on the other systems only.
	pastes := ws != nil && runtime.GOOS != "windows" && readline.DefaultIsTerminal()
	if pastes {
		store := pastesOf(ws)
		store.clean(time.Now())
		cfg.Stdin = newPasteReader(os.Stdin, store.save)
	}
	rl, err := readline.NewEx(cfg)
	if err != nil {
		return nil, nil, err
	}
	t := &terminal{rl: rl, pastes: pastes}
	if pastes {
		_, _ = io.WriteString(os.Stdout, pasteOn)
	}
	return t, t, nil
}

// Close gives the terminal back as it was.
func (t *terminal) Close() error {
	if t.pastes {
		_, _ = io.WriteString(os.Stdout, pasteOff)
	}
	return t.rl.Close()
}

// pastesOf is where loop keeps the pastes of a workspace.
func pastesOf(ws *agent.Workspace) pasteStore {
	return pasteStore{dir: filepath.Join(ws.StateDir, "pastes")}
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
		// A kdeps from before loop.compact refuses a workflow that has it.
		// loop then starts kdeps again without, and /compact says so.
		server, err := startKdeps(kdeps, ws, cfg, port, true, status)
		if engine.LacksCompact(err) {
			server, err = startKdeps(kdeps, ws, cfg, port, false, status)
		}
		if err != nil {
			return nil, err
		}
		return server, nil
	}
}

// startKdeps writes the workflow, with loop.compact or without, starts
// kdeps on it and waits until kdeps answers.
func startKdeps(kdeps string, ws *agent.Workspace, cfg config.Config, port int, compact bool, status func(string)) (*engine.Server, error) {
	workflow, err := ws.Write(agent.Window, agent.Options{Config: cfg, Port: port, Compact: compact})
	if err != nil {
		return nil, err
	}
	server, err := engine.Start(kdeps, workflow, ws, cfg, port)
	if err != nil {
		return nil, err
	}
	server.SetCompact(compact)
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
	if problem := server.ModelProblem(); problem != "" {
		server.Stop()
		return nil, errors.New("kdeps could not start the model " + cfg.Model + ": " + clip(problem, 400))
	}
	return server, nil
}

// KdepsModels gives the function that lists the local models that kdeps
// can download and run, the most downloaded first.
func KdepsModels(findKdeps func() (string, error)) func() ([]Model, error) {
	return func() ([]Model, error) {
		kdeps, err := findKdeps()
		if err != nil {
			return nil, err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		out, err := engine.Output(ctx, kdeps, "llamafile", "list")
		if err != nil {
			return nil, err
		}
		return parseModels(out), nil
	}
}

// parseModels reads the table of kdeps llamafile list: TYPE, ALIAS, PARAMS,
// QUANT, SIZE with its unit, DOWNLOADS, URL. It gives the most downloaded
// first. A name with a colon is one of several sizes of the same model.
func parseModels(table string) []Model {
	type row struct {
		model     Model
		downloads float64
	}
	var rows []row
	seen := map[string]bool{}
	for _, line := range strings.Split(table, "\n") {
		f := strings.Fields(line)
		if len(f) < 8 || f[0] == "TYPE" || strings.HasPrefix(f[0], "-") || seen[f[1]] {
			continue
		}
		seen[f[1]] = true
		rows = append(rows, row{Model{Name: f[1], About: f[2] + " parameters, " + f[4] + " " + f[5]}, count(f[6])})
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].downloads > rows[j].downloads })
	models := make([]Model, len(rows))
	for i, r := range rows {
		models[i] = r.model
	}
	return models
}

// count reads a number such as 4k or 1.2M.
func count(text string) float64 {
	scale := 1.0
	switch {
	case strings.HasSuffix(text, "k"):
		scale = 1e3
	case strings.HasSuffix(text, "M"):
		scale = 1e6
	}
	n, _ := strconv.ParseFloat(strings.TrimRight(text, "kM"), 64)
	return n * scale
}
