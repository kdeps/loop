// Package repl is the chat of loop in a terminal: a prompt with history,
// slash commands, @file references and shell lines, and the answer of the
// agent as rendered markdown. kdeps runs the agent in the background.
package repl

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strings"
	"time"

	"github.com/kdeps/loop/internal/agent"
	"github.com/kdeps/loop/internal/config"
	"github.com/kdeps/loop/internal/engine"
)

// Backend is a running agent: kdeps, or a stand-in for a test.
type Backend interface {
	// Ask runs one request and closes events after done or error.
	Ask(ctx context.Context, session, message string, events chan<- engine.Event)
	// Tools gives the tool calls that finish from now on.
	Tools() (<-chan engine.Tool, func())
	Stop()
}

// LineReader reads the lines that the user types.
type LineReader interface {
	// Readline gives the next line. It returns ErrInterrupt for Ctrl+C and
	// io.EOF for Ctrl+D.
	Readline() (string, error)
	SetPrompt(prompt string)
}

// ErrInterrupt is what a LineReader returns for Ctrl+C.
var ErrInterrupt = errors.New("interrupt")

// Options are the settings of one chat.
type Options struct {
	Home      string
	Workspace *agent.Workspace
	Config    config.Config
	Version   string
	// Start starts the agent for the workspace and returns when it answers.
	// status gets the progress, such as the lines of a model download.
	Start func(ws *agent.Workspace, cfg config.Config, status func(string)) (Backend, error)
	In    LineReader
	Out   io.Writer
	Style Style
	// Bell rings the terminal when an answer took longer than BellAfter.
	Bell      bool
	BellAfter time.Duration
	// Shell runs a line of the user. nil uses the shell of the system.
	Shell func(ctx context.Context, dir, line string) (string, error)
	// Edit opens text in the editor of the user and gives what they saved.
	Edit func(text string) (string, error)
	// Copy puts text on the clipboard.
	Copy func(text string) error
}

// REPL is a running chat.
type REPL struct {
	opts    Options
	cfg     config.Config
	ws      *agent.Workspace
	backend Backend
	last    string // the last answer, for /copy
}

type command struct {
	name, args, help string
	run              func(r *REPL, args string) (quit bool)
}

// commands are the slash commands, in the order of /help.
func commands() []command {
	return []command{
		{"help", "", "Show this list", (*REPL).cmdHelp},
		{"new", "", "Start a new conversation", (*REPL).cmdNew},
		{"clear", "", "The same as /new", (*REPL).cmdNew},
		{"model", "[name [backend]]", "Show the model, or change it for this chat", (*REPL).cmdModel},
		{"model default", "<name>", "Save the model that loop starts with", nil},
		{"permission", "[read-only|workspace-write|full]", "Show or set what the agent may do; loop keeps it", (*REPL).cmdPermission},
		{"session", "[list]", "List the conversations of this folder", (*REPL).cmdSession},
		{"session load", "<id>", "Continue an earlier conversation", nil},
		{"history", "", "Show this conversation again", (*REPL).cmdHistory},
		{"copy", "", "Copy the last answer to the clipboard", (*REPL).cmdCopy},
		{"editor", "", "Write the request in your editor", (*REPL).cmdEditor},
		{"tools", "", "List the tools that the agent can call", (*REPL).cmdTools},
		{"status", "", "Show the folder, the model and the conversation", (*REPL).cmdStatus},
		{"exit", "", "Leave (also /quit and Ctrl+D)", func(*REPL, string) bool { return true }},
		{"quit", "", "", func(*REPL, string) bool { return true }},
	}
}

// CommandNames are the words that Tab completes after a slash.
func CommandNames() []string {
	var names []string
	for _, c := range commands() {
		if !strings.Contains(c.name, " ") {
			names = append(names, "/"+c.name)
		}
	}
	return names
}

// Run chats until the user leaves. It returns an error only when the agent
// could not start.
func Run(opts Options) error {
	if opts.BellAfter == 0 {
		opts.BellAfter = 10 * time.Second
	}
	if opts.Shell == nil {
		opts.Shell = runShell
	}
	if opts.Edit == nil {
		opts.Edit = editText
	}
	if opts.Copy == nil {
		opts.Copy = copyText
	}
	r := &REPL{opts: opts, cfg: opts.Config, ws: opts.Workspace}
	if err := r.start(); err != nil {
		return err
	}
	defer func() {
		if r.backend != nil {
			r.backend.Stop()
		}
	}()
	r.say(r.opts.Style.Dim("Type a request. /help lists the commands, Ctrl+C stops an answer, Ctrl+D leaves."))
	if turns := r.ws.Turns(r.ws.Session); len(turns) > 0 {
		r.say(r.opts.Style.Dim(fmt.Sprintf("Continuing a conversation of %d turns. /new starts another, /history shows it.", len(turns))))
	}

	interrupts := 0
	for {
		line, err := r.readMessage()
		switch {
		case errors.Is(err, ErrInterrupt):
			// The first Ctrl+C on an empty prompt warns, the second leaves.
			if interrupts++; interrupts >= 2 {
				return nil
			}
			r.say(r.opts.Style.Dim("Press Ctrl+C again, or Ctrl+D, to leave."))
			continue
		case err != nil:
			return nil
		}
		interrupts = 0
		if line == "" {
			continue
		}
		if r.dispatch(line) {
			return nil
		}
	}
}

// readMessage reads one message. A line that ends with \ goes on in the next.
func (r *REPL) readMessage() (string, error) {
	r.opts.In.SetPrompt(r.opts.Style.Cyan("loop> "))
	var lines []string
	for {
		line, err := r.opts.In.Readline()
		if err != nil {
			return "", err
		}
		more := strings.HasSuffix(line, `\`)
		lines = append(lines, strings.TrimSuffix(line, `\`))
		if !more {
			return strings.TrimSpace(strings.Join(lines, "\n")), nil
		}
		r.opts.In.SetPrompt(r.opts.Style.Cyan("  ... "))
	}
}

// dispatch runs one line: a command, a shell line or a request.
func (r *REPL) dispatch(line string) (quit bool) {
	switch {
	case strings.HasPrefix(line, "!!"):
		r.shell(strings.TrimSpace(line[2:]), false)
	case strings.HasPrefix(line, "!"):
		r.shell(strings.TrimSpace(line[1:]), true)
	case strings.HasPrefix(line, "/"):
		name, args, _ := strings.Cut(line[1:], " ")
		for _, c := range commands() {
			if c.name == name && c.run != nil {
				return c.run(r, strings.TrimSpace(args))
			}
		}
		// A path such as /etc/hosts in a request is not a command.
		if strings.ContainsAny(name, "/.") {
			r.ask(line)
			return false
		}
		r.fail(fmt.Sprintf("No command /%s.%s /help lists the commands.", name, didYouMean(name)))
	default:
		r.ask(line)
	}
	return false
}

func didYouMean(name string) string {
	for _, known := range CommandNames() {
		known = known[1:]
		if len(name) >= 2 && (strings.HasPrefix(known, name) || strings.HasPrefix(name, known)) {
			return " Did you mean /" + known + "?"
		}
	}
	return ""
}

func (r *REPL) say(text string) { fmt.Fprintln(r.opts.Out, text) }

func (r *REPL) fail(text string) { r.say(r.opts.Style.Red(text)) }

// start starts the agent with the current settings, in place of a running one.
func (r *REPL) start() error {
	if r.backend != nil {
		r.backend.Stop()
		r.backend = nil
	}
	shown := false
	backend, err := r.opts.Start(r.ws, r.cfg, func(status string) {
		// Only a slow start says what it waits for, such as a model download.
		shown = true
		fmt.Fprintf(r.opts.Out, "\r\x1b[K%s", r.opts.Style.Dim(clip("kdeps: "+status, 100)))
	})
	if shown {
		fmt.Fprint(r.opts.Out, "\r\x1b[K")
	}
	if err != nil {
		return err
	}
	r.backend = backend
	return nil
}

func clip(text string, max int) string {
	if runes := []rune(text); len(runes) > max {
		return string(runes[:max-1]) + "…"
	}
	return text
}

// ask sends one request to the agent and shows the tool calls and the answer.
func (r *REPL) ask(message string) {
	if r.backend == nil {
		if err := r.start(); err != nil {
			r.fail(err.Error())
			return
		}
	}
	expanded, notes := expandRefs(message, r.ws.Dir)
	for _, note := range notes {
		r.say(r.opts.Style.Dim("  " + note))
	}

	// Ctrl+C stops the answer and keeps the chat.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	interrupt := make(chan os.Signal, 1)
	signal.Notify(interrupt, os.Interrupt)
	defer signal.Stop(interrupt)

	events := make(chan engine.Event, 16)
	tools, unsubscribe := r.backend.Tools()
	defer unsubscribe()
	go r.backend.Ask(ctx, r.ws.Session, expanded, events)

	turn := agent.Turn{Message: message}
	started := time.Now()
	spin := time.NewTicker(120 * time.Millisecond)
	defer spin.Stop()
	frames := []rune("⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏")
	frame := 0
	clear := func() {
		if r.opts.Style.Color {
			fmt.Fprint(r.opts.Out, "\r\x1b[K")
		}
	}
	showTool := func(tool engine.Tool) {
		turn.Tools = append(turn.Tools, tool)
		clear()
		r.say(r.opts.Style.Dim(fmt.Sprintf("  ✓ %s  %s", tool.Name, millis(tool.Millis))))
	}

	for {
		select {
		case <-interrupt:
			cancel()
		case <-spin.C:
			if r.opts.Style.Color {
				frame++
				fmt.Fprintf(r.opts.Out, "\r\x1b[K%s", r.opts.Style.Dim(fmt.Sprintf("%c Working  %s",
					frames[frame%len(frames)], time.Since(started).Round(time.Second))))
			}
		case tool := <-tools:
			showTool(tool)
		case ev, open := <-events:
			if !open {
				clear()
				return
			}
			switch ev.Name {
			case "done":
				// Tool lines can come a moment after the answer.
				for drained := false; !drained; {
					select {
					case tool := <-tools:
						showTool(tool)
					case <-time.After(50 * time.Millisecond):
						drained = true
					}
				}
				clear()
				turn.Answer, r.last = ev.Text, ev.Text
				r.ws.AppendTurn(turn)
				if strings.TrimSpace(ev.Text) == "" {
					r.say(r.opts.Style.Dim("(The agent gave no text.)"))
				} else {
					fmt.Fprint(r.opts.Out, "\n"+r.opts.Style.Markdown(ev.Text)+"\n")
				}
				if r.opts.Bell && time.Since(started) >= r.opts.BellAfter {
					fmt.Fprint(r.opts.Out, "\a")
				}
				return
			case "error":
				clear()
				if ctx.Err() != nil {
					turn.Stopped = true
					r.say(r.opts.Style.Dim("Stopped."))
				} else {
					turn.Error = ev.Text
					r.fail(ev.Text)
					if strings.Contains(ev.Text, "no model configured") {
						r.say("Name a model with /model NAME, or get a local one with: kdeps model ministral3")
					}
				}
				r.ws.AppendTurn(turn)
				return
			}
			// text and restart are a preview. The answer of done is shown whole.
		}
	}
}

func millis(n int) string {
	if n < 1000 {
		return fmt.Sprintf("%d ms", n)
	}
	return fmt.Sprintf("%.1f s", float64(n)/1000)
}

// shell runs a line of the user in the folder. With tell, the output goes
// to the agent as a request, so that it can act on it.
func (r *REPL) shell(line string, tell bool) {
	if line == "" {
		r.fail("Give a command after the !")
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	output, err := r.opts.Shell(ctx, r.ws.Dir, line)
	stop()
	output = strings.TrimRight(output, "\n")
	if output != "" {
		r.say(output)
	}
	result := "It ended with no error."
	if err != nil {
		result = "It failed: " + err.Error()
		r.fail(result)
	}
	if !tell {
		return
	}
	const kept = 16 * 1024
	if len(output) > kept {
		output = "(the start is left out)\n" + output[len(output)-kept:]
	}
	r.ask(fmt.Sprintf("I ran this command in the folder:\n\n```\n%s\n```\n\n%s Its output:\n\n```\n%s\n```", line, result, output))
}

func (r *REPL) cmdHelp(string) bool {
	r.say(r.opts.Style.Bold("Commands"))
	for _, c := range commands() {
		if c.help == "" {
			continue
		}
		r.say(fmt.Sprintf("  %-46s %s", strings.TrimSpace("/"+c.name+" "+c.args), c.help))
	}
	r.say(fmt.Sprintf("  %-46s %s", "! <command>", "Run a shell command and give its output to the agent"))
	r.say(fmt.Sprintf("  %-46s %s", "!! <command>", "Run a shell command and tell the agent nothing"))
	r.say("")
	r.say("@file.txt in a request puts the text of that file in it. A line that ends with \\ goes on in the next line.")
	r.say("Ctrl+C stops an answer. Tab completes a command, Up repeats a line, Ctrl+R searches the earlier lines.")
	return false
}

func (r *REPL) cmdNew(string) bool {
	if err := r.ws.NewSession(); err != nil {
		r.fail(err.Error())
		return false
	}
	r.last = ""
	r.say("A new conversation. /session lists the earlier ones.")
	return false
}

func (r *REPL) cmdStatus(string) bool {
	model := r.cfg.Model
	if r.cfg.Backend != "" {
		model += " on " + r.cfg.Backend
	}
	r.say(fmt.Sprintf("loop          %s", r.opts.Version))
	r.say(fmt.Sprintf("folder        %s", r.ws.Dir))
	r.say(fmt.Sprintf("model         %s", model))
	r.say(fmt.Sprintf("permission    %s", r.cfg.Mode))
	r.say(fmt.Sprintf("conversation  %s (%d turns)", r.ws.Session, len(r.ws.Turns(r.ws.Session))))
	return false
}

func (r *REPL) cmdTools(string) bool {
	if len(r.cfg.Tools) == 0 {
		r.say("The agent can call every built-in tool of kdeps.")
		return false
	}
	r.say(strings.Join(r.cfg.Tools, ", "))
	r.say(r.opts.Style.Dim("Set tools: in " + config.Path(r.opts.Home) + " to change the list."))
	return false
}

// restart applies changed settings: kdeps starts again with them. On a
// failure the old settings come back.
func (r *REPL) restart(next config.Config) bool {
	if err := next.Validate(); err != nil {
		r.fail(err.Error())
		return false
	}
	old := r.cfg
	r.cfg = next
	if err := r.start(); err != nil {
		r.fail(err.Error())
		r.cfg = old
		if err := r.start(); err != nil {
			r.fail("kdeps does not start with the old settings either: " + err.Error())
		}
		return false
	}
	return true
}

func (r *REPL) cmdModel(args string) bool {
	fields := strings.Fields(args)
	switch {
	case len(fields) == 0:
		model := r.cfg.Model
		if r.cfg.Backend != "" {
			model += " on " + r.cfg.Backend
		}
		r.say("Model: " + model)
		r.say(r.opts.Style.Dim("/model NAME [BACKEND] changes it for this chat. /model default NAME saves it. kdeps model lists the local models."))
	case fields[0] == "default":
		if len(fields) != 2 {
			r.fail("Use: /model default NAME")
			return false
		}
		if err := config.Set(r.opts.Home, "model", fields[1]); err != nil {
			r.fail(err.Error())
			return false
		}
		r.say("loop starts with the model " + fields[1] + " from now on.")
	case len(fields) > 2:
		r.fail("Use: /model NAME [BACKEND]")
	default:
		next := r.cfg
		next.Model = fields[0]
		if len(fields) == 2 {
			next.Backend = fields[1]
		}
		if r.restart(next) {
			r.say("The model is now " + next.Model + ". The conversation goes on.")
		}
	}
	return false
}

func (r *REPL) cmdPermission(args string) bool {
	if args == "" {
		r.say("Permission: " + r.cfg.Mode)
		r.say(r.opts.Style.Dim("read-only reads and searches. workspace-write also changes files and runs commands. full calls every tool."))
		return false
	}
	mode := config.NormalMode(args)
	if mode == config.ModeAsk {
		r.fail("This chat cannot ask before a tool call yet. Start loop with --mode ask for the prompt of kdeps, which can.")
		return false
	}
	next := r.cfg
	next.Mode = mode
	if !r.restart(next) {
		return false
	}
	if err := config.Set(r.opts.Home, "mode", mode); err != nil {
		r.fail("The permission is set for this chat, but not saved: " + err.Error())
		return false
	}
	r.say("Permission: " + mode + ". loop keeps it for the next start.")
	return false
}

func (r *REPL) cmdSession(args string) bool {
	fields := strings.Fields(args)
	if len(fields) == 2 && fields[0] == "load" {
		found, err := r.ws.UseSession(fields[1])
		switch {
		case err != nil:
			r.fail(err.Error())
		case !found:
			r.fail("No conversation, or more than one, starts with " + fields[1] + ". /session lists them.")
		default:
			r.last = ""
			r.say(fmt.Sprintf("Continuing %s (%d turns). /history shows it.", r.ws.Session, len(r.ws.Turns(r.ws.Session))))
		}
		return false
	}
	if len(fields) > 1 || (len(fields) == 1 && fields[0] != "list") {
		r.fail("Use: /session, or /session load ID")
		return false
	}
	sessions := r.ws.Sessions()
	if len(sessions) == 0 {
		r.say("No conversation of this folder has a turn yet.")
		return false
	}
	for _, s := range sessions {
		mark := "  "
		if s.ID == r.ws.Session {
			mark = "* "
		}
		first := clip(strings.Join(strings.Fields(s.First), " "), 60)
		r.say(fmt.Sprintf("%s%s  %s  %2d turns  %s", mark, s.ID, s.Updated.Local().Format("2006-01-02 15:04"), s.Turns, first))
	}
	r.say(r.opts.Style.Dim("/session load ID continues one. The start of an ID is enough."))
	return false
}

func (r *REPL) cmdHistory(string) bool {
	turns := r.ws.Turns(r.ws.Session)
	if len(turns) == 0 {
		r.say("This conversation has no turn yet.")
		return false
	}
	for _, turn := range turns {
		r.say(r.opts.Style.Cyan("loop> ") + turn.Message)
		for _, tool := range turn.Tools {
			r.say(r.opts.Style.Dim(fmt.Sprintf("  ✓ %s  %s", tool.Name, millis(tool.Millis))))
		}
		switch {
		case turn.Stopped:
			r.say(r.opts.Style.Dim("Stopped."))
		case turn.Error != "":
			r.fail(turn.Error)
		default:
			fmt.Fprint(r.opts.Out, "\n"+r.opts.Style.Markdown(turn.Answer)+"\n")
		}
	}
	return false
}

func (r *REPL) cmdCopy(string) bool {
	if r.last == "" {
		if turns := r.ws.Turns(r.ws.Session); len(turns) > 0 {
			r.last = turns[len(turns)-1].Answer
		}
	}
	if r.last == "" {
		r.fail("There is no answer to copy yet.")
		return false
	}
	if err := r.opts.Copy(r.last); err != nil {
		r.fail("Could not copy: " + err.Error())
		return false
	}
	r.say("Copied the last answer.")
	return false
}

func (r *REPL) cmdEditor(string) bool {
	text, err := r.opts.Edit("")
	if err != nil {
		r.fail("The editor did not work: " + err.Error())
		return false
	}
	if text = strings.TrimSpace(text); text == "" {
		r.say("The file was empty: nothing sent.")
		return false
	}
	r.say(r.opts.Style.Dim(clip(strings.Join(strings.Fields(text), " "), 100)))
	r.ask(text)
	return false
}

// runShell runs a line with the shell of the system and gives its output.
func runShell(ctx context.Context, dir, line string) (string, error) {
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(ctx, "cmd", "/C", line)
	} else {
		cmd = exec.CommandContext(ctx, "sh", "-c", line)
	}
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// editText opens text in $VISUAL, $EDITOR, or the usual editor of the system.
func editText(text string) (string, error) {
	file, err := os.CreateTemp("", "loop-*.md")
	if err != nil {
		return "", err
	}
	defer os.Remove(file.Name())
	if _, err := file.WriteString(text); err != nil {
		return "", err
	}
	file.Close()

	editor := os.Getenv("VISUAL")
	if editor == "" {
		editor = os.Getenv("EDITOR")
	}
	if editor == "" {
		editor = "vi"
		if runtime.GOOS == "windows" {
			editor = "notepad"
		}
	}
	// The variable can hold arguments, such as "code --wait".
	parts := strings.Fields(editor)
	cmd := exec.Command(parts[0], append(parts[1:], file.Name())...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return "", err
	}
	data, err := os.ReadFile(file.Name())
	return string(data), err
}

// copyText puts text on the clipboard with the program that the system has.
func copyText(text string) error {
	var candidates [][]string
	switch runtime.GOOS {
	case "darwin":
		candidates = [][]string{{"pbcopy"}}
	case "windows":
		candidates = [][]string{{"clip"}}
	default:
		candidates = [][]string{{"wl-copy"}, {"xclip", "-selection", "clipboard"}, {"xsel", "--clipboard", "--input"}}
	}
	for _, candidate := range candidates {
		path, err := exec.LookPath(candidate[0])
		if err != nil {
			continue
		}
		cmd := exec.Command(path, candidate[1:]...)
		cmd.Stdin = strings.NewReader(text)
		return cmd.Run()
	}
	return errors.New("no clipboard program found (wl-copy, xclip or xsel)")
}
