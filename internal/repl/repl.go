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
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kdeps/loop/internal/agent"
	"github.com/kdeps/loop/internal/config"
	"github.com/kdeps/loop/internal/engine"
	"github.com/kdeps/loop/internal/skills"
)

// Backend is a running agent: kdeps, or a stand-in for a test.
type Backend interface {
	// Ask runs one request and closes events after done or error.
	// files are paths of pictures and documents for the model.
	Ask(ctx context.Context, session, message string, files []string, events chan<- engine.Event)
	// CanCompact says that Compact works: an older kdeps cannot do it.
	CanCompact() bool
	// Compact replaces the older turns of a conversation with a summary and
	// gives the summary, which is empty when the conversation is too short.
	Compact(ctx context.Context, session string) (string, error)
	// Tools gives the tool calls that finish from now on.
	Tools() (<-chan engine.Tool, func())
	// Approvals gives the tool calls that start to wait for the user.
	Approvals() (<-chan engine.Approval, func())
	// Question is what to ask the user about a waiting call.
	Question(ctx context.Context, id string) string
	// Answer allows or refuses a waiting call.
	Answer(ctx context.Context, id string, allow bool) error
	// NoModel says that kdeps found no model, and answers with PyBot.
	NoModel() bool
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
	// Models lists the models that the user can pick from. nil lists none.
	Models func() ([]Model, error)
	// Resume asks which conversation to continue before the first prompt.
	Resume bool
	// NotesDir is where kdeps keeps what the agent remembers about the
	// folder, as one markdown file for each fact. Empty finds it.
	NotesDir string
	// Shell runs a line of the user. nil uses the shell of the system.
	Shell func(ctx context.Context, dir, line string) (string, error)
	// Edit opens text in the editor of the user and gives what they saved.
	Edit func(text string) (string, error)
	// Copy puts text on the clipboard.
	Copy func(text string) error
}

// Model is one model that /model offers.
type Model struct {
	Name string
	// About says what the user wants to know before they pick: the size.
	About string
}

// REPL is a running chat.
type REPL struct {
	opts    Options
	cfg     config.Config
	ws      *agent.Workspace
	backend Backend
	last    string // the last answer, for /copy
	// skillRoots are the places with skills that the running kdeps knows.
	skillRoots []string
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
		{"model", "[name [backend]]", "Change the model for this chat. No name lists models to pick from", (*REPL).cmdModel},
		{"model list", "[words]", "List the local models, or those that match the words", nil},
		{"model default", "<name>", "Save the model that loop starts with", nil},
		{"permission", "[read-only|ask|workspace-write|full]", "Show or set what the agent may do; loop keeps it", (*REPL).cmdPermission},
		{"thinking", "[none|minimal|low|medium|high|xhigh|auto]", "Show or set how much the model reasons; loop keeps it", (*REPL).cmdThinking},
		{"context", "[size|auto]", "Show or set the context of the model, such as 32k; loop keeps it", (*REPL).cmdContext},
		{"judges", "[on|off]", "Show or set the review of each answer by judges; loop keeps it", (*REPL).cmdJudges},
		{"compact", "", "Make the conversation shorter: a summary takes the place of its older turns", (*REPL).cmdCompact},
		{"plan", "[on|off|request]", "The agent writes a plan before it works; loop keeps it. With a request: a plan for that request", (*REPL).cmdPlan},
		{"memory", "[show <name>|search <words>]", "Show what the agent remembers about this folder", (*REPL).cmdMemory},
		{"session", "", "Pick a conversation of this folder to continue", (*REPL).cmdSession},
		{"session list", "", "List the conversations of this folder", nil},
		{"session load", "<id>", "Continue an earlier conversation", nil},
		{"history", "", "Show this conversation again", (*REPL).cmdHistory},
		{"copy", "", "Copy the last answer to the clipboard", (*REPL).cmdCopy},
		{"editor", "", "Write the request in your editor", (*REPL).cmdEditor},
		{"tools", "", "List the tools that the agent can call", (*REPL).cmdTools},
		{"skills", "", "List the skills that the agent can use; /<skill> [words] uses one", (*REPL).cmdSkills},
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

	r.firstModel()

	if opts.Resume {
		r.pickSession()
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
		if r.useSkill(name, strings.TrimSpace(args), line) {
			return false
		}
		// A path such as /etc/hosts in a request is not a command.
		if strings.ContainsAny(name, "/.") {
			r.request(line)
			return false
		}
		r.fail(fmt.Sprintf("No command /%s.%s /help lists the commands.", name, didYouMean(name)))
	default:
		r.request(line)
	}
	return false
}

// request sends what the user typed: with /plan on, the agent first writes
// a plan and then does the work.
func (r *REPL) request(line string) {
	if r.cfg.Plan && len(strings.Fields(line)) >= planMinWords {
		r.planned(line)
		return
	}
	r.ask(line)
}

// planMinWords is how many words a request needs to get a plan with /plan
// on: "yes" and "go on" get none.
const planMinWords = 3

// The two requests of a planned task. The plan is a turn of the
// conversation, so the agent has it when it does the work.
const (
	planRequest = "Do not do this task yet. Do not change a file, and do not run a command that changes something. " +
		"Read what you need to know first. Then write a short numbered plan for the task: " +
		"each step names what to do and the files it is about. Stop after the plan.\n\nThe task:\n"
	planCarryOut = "Now carry out the plan, step by step. When you are done, say what you did for each step, " +
		"and say which steps you did not do."
	planCarryOutShown = "(carry out the plan)"
)

// planned asks the agent for a plan for a request, shows it, and then asks
// the agent to carry it out. A plan that failed or that the user stopped is
// not carried out.
func (r *REPL) planned(line string) {
	r.say(r.opts.Style.Dim("  Plan first. Ctrl+C stops it; /plan off turns this off."))
	if !r.askAs(line, planRequest+line) {
		return
	}
	r.say(r.opts.Style.Dim("  Now the work."))
	r.askAs(planCarryOutShown, planCarryOut)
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
	r.skillRoots = skills.Roots(r.ws.Skills(r.cfg))
	return nil
}

func clip(text string, max int) string {
	if runes := []rune(text); len(runes) > max {
		return string(runes[:max-1]) + "…"
	}
	return text
}

// ask sends one request to the agent and shows the tool calls and the answer.
func (r *REPL) ask(message string) { r.askAs(message, message) }

// askAs sends a request that the conversation shows as message, and that
// the agent reads as sent. It says whether the agent answered.
func (r *REPL) askAs(message, sent string) (answered bool) {
	if r.backend == nil {
		if err := r.start(); err != nil {
			r.fail(err.Error())
			return false
		}
	}
	expanded, files, notes := expandRefs(sent, r.ws.Dir, pastesOf(r.ws))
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
	approvals, unask := r.backend.Approvals()
	defer unask()
	go r.backend.Ask(ctx, r.ws.Session, expanded, files, events)

	turn := agent.Turn{Message: message}
	started := time.Now()
	spin := time.NewTicker(120 * time.Millisecond)
	defer spin.Stop()
	frames := []rune("⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏")
	frame := 0
	preview := "" // what the model has written so far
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
				status := fmt.Sprintf("%c Working  %s", frames[frame%len(frames)], time.Since(started).Round(time.Second))
				if tail := lastWords(preview, 64); tail != "" {
					status += "  " + tail
				}
				fmt.Fprintf(r.opts.Out, "\r\x1b[K%s", r.opts.Style.Dim(status))
			}
		case tool := <-tools:
			showTool(tool)
		case approval := <-approvals:
			clear()
			r.approve(ctx, approval)
		case ev, open := <-events:
			if !open {
				clear()
				return false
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
				return true
			case "error":
				clear()
				if ctx.Err() != nil {
					turn.Stopped = true
					r.say(r.opts.Style.Dim("Stopped."))
				} else {
					turn.Error = ev.Text
					r.fail(ev.Text)
					if strings.Contains(ev.Text, "no model configured") {
						r.say("Name a model, such as: /model ministral3 (a local model, which kdeps downloads the first time)")
					}
				}
				r.ws.AppendTurn(turn)
				return false
			case "text":
				// A preview on the status line: kdeps holds text back that
				// could be a tool call, so only done has the whole answer.
				preview += ev.Text
			case "restart":
				preview = ""
			}
		}
	}
}

// approve asks the user about a tool call that waits, and tells kdeps the
// answer. Only y and yes allow the call: Enter, Ctrl+C and the end of the
// input refuse it.
func (r *REPL) approve(ctx context.Context, approval engine.Approval) {
	text := r.backend.Question(ctx, approval.ID)
	if text == "" {
		text = "Run " + approval.Tool + "?"
	}
	r.opts.In.SetPrompt(r.opts.Style.Bold(control.ReplaceAllString(text, "")) + " [y/N] ")
	line, err := r.opts.In.Readline()
	answer := strings.ToLower(strings.TrimSpace(line))
	allow := err == nil && (answer == "y" || answer == "yes")
	if err := r.backend.Answer(ctx, approval.ID, allow); err != nil {
		r.fail(err.Error())
		return
	}
	if !allow {
		r.say(r.opts.Style.Dim("  Refused."))
	}
}

// lastWords is the end of text on one line, at most max characters, with
// control characters taken out.
func lastWords(text string, max int) string {
	text = control.ReplaceAllString(strings.Join(strings.Fields(text), " "), "")
	if runes := []rune(text); len(runes) > max {
		return "…" + string(runes[len(runes)-max:])
	}
	return text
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

// cmdSkills lists the skills of the user and of the folder.
func (r *REPL) cmdSkills(string) bool {
	list := r.ws.Skills(r.cfg)
	home, _ := os.UserHomeDir()
	if len(list) == 0 {
		r.say("No skills. A skill is a markdown file that tells the agent how to do one kind of work.")
		r.say(r.opts.Style.Dim("Put one in " + filepath.Join(home, ".kdeps", "skills", "<name>", "SKILL.md") +
			", or in .kdeps/skills of this folder, with name: and description: at the top."))
		return false
	}
	for _, skill := range list {
		r.say(fmt.Sprintf("  /%-22s %s", skill.Name, skill.Description))
	}
	r.say(r.opts.Style.Dim("/<skill> [words] uses one for a request. The agent also reads one when a request needs it."))
	// kdeps got the places of the skills when it started: tell it of a new place.
	if !slices.Equal(skills.Roots(list), r.skillRoots) {
		if err := r.start(); err != nil {
			r.fail(err.Error())
		}
	}
	return false
}

// useSkill sends a request with the text of the skill name. It says no when
// there is no such skill.
func (r *REPL) useSkill(name, words, line string) bool {
	for _, skill := range r.ws.Skills(r.cfg) {
		if skill.Name != name {
			continue
		}
		sent := fmt.Sprintf("Follow the skill %q for this request. Its files are in the folder %s.\n\n--- skill %s ---\n%s\n--- end of skill %s ---",
			skill.Name, filepath.Dir(skill.File), skill.Name, skill.Body, skill.Name)
		if words != "" {
			sent += "\n\n" + words
		}
		r.askAs(line, sent)
		return true
	}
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

// pickCount is how many models or conversations a list offers at once.
const pickCount = 15

// models gives the models to pick from that match every word.
func (r *REPL) models(words []string) ([]Model, bool) {
	if r.opts.Models == nil {
		return nil, true
	}
	all, err := r.opts.Models()
	if err != nil {
		r.fail("Could not list the models: " + err.Error())
		return nil, false
	}
	var found []Model
	for _, model := range all {
		// The other sizes of a model show only when the user searches.
		if len(words) == 0 && strings.Contains(model.Name, ":") {
			continue
		}
		text := strings.ToLower(model.Name + " " + model.About)
		match := true
		for _, word := range words {
			match = match && strings.Contains(text, strings.ToLower(word))
		}
		if match {
			found = append(found, model)
		}
	}
	return found, true
}

// choose asks for a number from 1 to n, or other text. It gives 0 for
// Enter, for Ctrl+C and for the end of the input.
func (r *REPL) choose(question string, n int) (number int, text string) {
	r.opts.In.SetPrompt(question)
	line, err := r.opts.In.Readline()
	if err != nil {
		return 0, ""
	}
	line = strings.TrimSpace(line)
	if picked, err := strconv.Atoi(line); err == nil {
		if picked < 1 || picked > n {
			r.fail(fmt.Sprintf("Type a number from 1 to %d.", n))
			return 0, ""
		}
		return picked, ""
	}
	return 0, line
}

func (r *REPL) listModels(words []string) []Model {
	found, ok := r.models(words)
	if !ok {
		return nil
	}
	if len(found) == 0 {
		if len(words) > 0 {
			r.say("No local model matches " + strings.Join(words, " ") + ".")
		}
		return nil
	}
	shown := found
	if len(shown) > pickCount {
		shown = shown[:pickCount]
	}
	for i, model := range shown {
		r.say(fmt.Sprintf("  %2d  %-24s %s", i+1, model.Name, r.opts.Style.Dim(model.About)))
	}
	if len(found) > len(shown) {
		r.say(r.opts.Style.Dim(fmt.Sprintf("  and %d more: /model list WORDS narrows the list", len(found)-len(shown))))
	}
	return shown
}

// firstModels are the local models that loop offers when none is set.
var firstModels = []Model{
	{"qwen3.5:4b", "runs on this computer, calls tools, 3.9 GB download"},
	{"ministral3", "runs on this computer, calls tools, 3.2 GB download"},
}

// firstModel asks for a model when the settings name none and kdeps has
// none to choose: kdeps would answer with PyBot, a rule-based chatbot that
// cannot read or change files.
func (r *REPL) firstModel() {
	if r.cfg.Model != "auto" || r.backend == nil || !r.backend.NoModel() {
		return
	}
	r.say("")
	r.say(r.opts.Style.Bold("loop has no model yet."))
	r.say("Without one, kdeps answers with PyBot, a rule-based chatbot that cannot read or change files.")
	for i, model := range firstModels {
		r.say(fmt.Sprintf("  %d. %-12s %s", i+1, model.Name, r.opts.Style.Dim(model.About)))
	}
	r.say(r.opts.Style.Dim("Or type another name. A cloud model, such as claude-sonnet-5-5, needs its key in the settings of kdeps (kdeps config --edit)."))
	number, name := r.choose("Number or name (Enter goes on without a model): ", len(firstModels))
	if number > 0 {
		name = firstModels[number-1].Name
	}
	fields := strings.Fields(name)
	if len(fields) == 0 {
		r.say(r.opts.Style.Dim("No model chosen. /model picks one later."))
		return
	}
	next := r.cfg
	next.Model = fields[0]
	if len(fields) > 1 {
		next.Backend = fields[1]
	}
	r.say(r.opts.Style.Dim("Starting " + next.Model + ". A local model is downloaded the first time, which takes a few minutes."))
	if !r.restart(next) {
		return
	}
	if err := config.Set(r.opts.Home, "model", next.Model); err != nil {
		r.fail("Set for this chat, but not saved: " + err.Error())
		return
	}
	if len(fields) > 1 {
		_ = config.Set(r.opts.Home, "backend", next.Backend)
	}
	r.say("The model is " + next.Model + ". loop keeps it for the next start; /model changes it.")
}

func (r *REPL) setModel(name, backend string) {
	next := r.cfg
	next.Model = name
	if backend != "" {
		next.Backend = backend
	}
	if r.restart(next) {
		r.say("The model is now " + next.Model + ". The conversation goes on.")
	}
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
		shown := r.listModels(nil)
		if len(shown) == 0 {
			r.say(r.opts.Style.Dim("/model NAME [BACKEND] changes it for this chat. /model default NAME saves it."))
			return false
		}
		r.say(r.opts.Style.Dim("These run on this computer: kdeps downloads one the first time. A cloud model works by its name too."))
		number, name := r.choose("Number or name (Enter keeps "+r.cfg.Model+"): ", len(shown))
		switch {
		case number > 0:
			r.setModel(shown[number-1].Name, "")
		case name != "":
			parts := strings.Fields(name)
			r.setModel(parts[0], strings.Join(parts[1:], ""))
		}
	case fields[0] == "list":
		if r.opts.Models == nil {
			r.say("This loop cannot list models. Name one: /model NAME")
			return false
		}
		r.listModels(fields[1:])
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
		backend := ""
		if len(fields) == 2 {
			backend = fields[1]
		}
		r.setModel(fields[0], backend)
	}
	return false
}

func (r *REPL) cmdPermission(args string) bool {
	if args == "" {
		r.say("Permission: " + r.cfg.Mode)
		r.say(r.opts.Style.Dim("read-only reads and searches. ask asks you before each call that changes something. workspace-write changes files and runs commands. full calls every tool."))
		return false
	}
	mode := config.NormalMode(args)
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

// keep applies a changed setting and saves it under key in the settings
// file. It says what when it worked.
func (r *REPL) keep(next config.Config, key string, value any, done string) {
	if !r.restart(next) {
		return
	}
	if err := config.Set(r.opts.Home, key, value); err != nil {
		r.fail("Set for this chat, but not saved: " + err.Error())
		return
	}
	r.say(done + " loop keeps it for the next start.")
}

func (r *REPL) cmdThinking(args string) bool {
	if args == "" {
		mode := r.cfg.Thinking
		if mode == "" {
			mode = "auto (kdeps turns it on for a model that reasons)"
		}
		r.say("Thinking: " + mode)
		r.say(r.opts.Style.Dim("One of " + strings.Join(config.ThinkingModes(), ", ") + "."))
		return false
	}
	next := r.cfg
	next.Thinking = args
	r.keep(next, "thinking", args, "Thinking: "+args+".")
	return false
}

// tokens reads a number of tokens such as 32768 or 32k.
func tokens(text string) (int, bool) {
	scale := 1
	if lower := strings.ToLower(text); strings.HasSuffix(lower, "k") {
		scale, text = 1024, lower[:len(lower)-1]
	}
	n, err := strconv.Atoi(text)
	return n * scale, err == nil && n > 0
}

func (r *REPL) cmdContext(args string) bool {
	switch {
	case args == "":
		size := "auto (kdeps chooses: 8192 for a local model)"
		if r.cfg.ContextLength > 0 {
			size = strconv.Itoa(r.cfg.ContextLength) + " tokens"
		}
		r.say("Context: " + size)
	case args == "auto":
		next := r.cfg
		next.ContextLength = 0
		r.keep(next, "contextLength", 0, "Context: auto.")
	default:
		size, ok := tokens(args)
		if !ok {
			r.fail("Use: /context SIZE, such as 32768 or 32k, or /context auto")
			return false
		}
		next := r.cfg
		next.ContextLength = size
		r.keep(next, "contextLength", size, fmt.Sprintf("Context: %d tokens.", size))
	}
	return false
}

func (r *REPL) cmdJudges(args string) bool {
	switch args {
	case "":
		state := "off"
		if r.cfg.Judges {
			state = "on: kdeps picks up to 3 judges for each answer"
		}
		r.say("Judges: " + state)
	case "on", "auto", "off":
		next := r.cfg
		next.Judges = args != "off"
		r.keep(next, "judges", next.Judges, "Judges: "+args+".")
	default:
		r.fail("Use: /judges on, or /judges off")
	}
	return false
}

// cmdCompact makes the conversation shorter. kdeps writes a summary of the
// older turns and keeps the last ones.
func (r *REPL) cmdCompact(string) bool {
	if r.backend == nil {
		if err := r.start(); err != nil {
			r.fail(err.Error())
			return false
		}
	}
	if !r.backend.CanCompact() {
		r.fail("The kdeps on this computer is too old for /compact. Install the newest kdeps, run: kdeps upgrade, and start loop again.")
		r.say("kdeps still makes a conversation shorter by itself when it does not fit in the context of the model. /new starts a new one.")
		return false
	}
	// Ctrl+C stops the summary and keeps the conversation as it is.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	interrupt := make(chan os.Signal, 1)
	signal.Notify(interrupt, os.Interrupt)
	defer signal.Stop(interrupt)
	go func() {
		select {
		case <-interrupt:
			cancel()
		case <-ctx.Done():
		}
	}()
	r.say(r.opts.Style.Dim("  The model writes a summary of the older turns ..."))
	summary, err := r.backend.Compact(ctx, r.ws.Session)
	switch {
	case ctx.Err() != nil:
		r.say(r.opts.Style.Dim("Stopped. The conversation is as it was."))
	case err != nil:
		r.fail("The conversation is as it was: " + err.Error())
	case summary == "":
		r.say("Nothing to make shorter: the conversation has fewer than 5 turns.")
	default:
		fmt.Fprint(r.opts.Out, "\n"+r.opts.Style.Markdown(summary)+"\n")
		r.say(r.opts.Style.Dim("This summary is now in the place of the older turns. The last 3 turns are as they were. /history still shows all of them."))
	}
	return false
}

// cmdPlan shows or sets whether the agent plans each request first, or
// plans one request.
func (r *REPL) cmdPlan(args string) bool {
	switch args {
	case "":
		state := "off: /plan on turns it on, /plan REQUEST plans one request"
		if r.cfg.Plan {
			state = "on: the agent writes a plan for each request, then does the work"
		}
		r.say("Plan: " + state)
	case "on", "off":
		r.cfg.Plan = args == "on"
		// The plan is a request of loop: kdeps needs no restart for it.
		if err := config.Set(r.opts.Home, "plan", r.cfg.Plan); err != nil {
			r.fail("Set for this chat, but not saved: " + err.Error())
			return false
		}
		r.say("Plan: " + args + ". loop keeps it for the next start.")
	default:
		r.planned(args)
	}
	return false
}

// notesDir is where kdeps keeps the memory notes of the folder.
func (r *REPL) notesDir() string {
	if r.opts.NotesDir != "" {
		return r.opts.NotesDir
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".kdeps", "notes", "projects", filepath.Base(r.ws.Dir), "memory")
}

func (r *REPL) cmdMemory(args string) bool {
	dir := r.notesDir()
	entries, _ := os.ReadDir(dir)
	type note struct{ name, text string }
	var notes []note
	for _, entry := range entries {
		name, isNote := strings.CutSuffix(entry.Name(), ".md")
		if !isNote {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err == nil {
			notes = append(notes, note{name, string(data)})
		}
	}
	if len(notes) == 0 {
		r.say("The agent remembers nothing about this folder yet. Say \"remember that ...\" to save a fact.")
		return false
	}
	verb, rest, _ := strings.Cut(args, " ")
	rest = strings.TrimSpace(rest)
	switch {
	case verb == "show" && rest != "":
		for _, n := range notes {
			if n.name == rest || strings.HasPrefix(n.name, rest) {
				r.say(r.opts.Style.Bold(n.name))
				fmt.Fprint(r.opts.Out, r.opts.Style.Markdown(n.text))
				return false
			}
		}
		r.fail("No note starts with " + rest + ". /memory lists them.")
	case verb == "" || (verb == "search" && rest != ""):
		shown, records := 0, 0
		for _, n := range notes {
			if verb == "search" && !strings.Contains(strings.ToLower(n.name+" "+n.text), strings.ToLower(rest)) {
				continue
			}
			// kdeps also keeps a record of each tool call and of the last
			// turn here. They show only in a search.
			if verb == "" && (strings.HasPrefix(n.name, "status-") || strings.HasPrefix(n.name, "turn-")) {
				records++
				continue
			}
			shown++
			r.say(fmt.Sprintf("  %-40s %s", clip(n.name, 40), r.opts.Style.Dim(clip(firstLine(n.text), 60))))
		}
		if records > 0 {
			r.say(r.opts.Style.Dim(fmt.Sprintf("  and %d records of tool calls and turns: /memory search status shows them", records)))
		}
		if shown == 0 && records == 0 {
			r.say("No note has " + rest + ".")
			return false
		}
		r.say(r.opts.Style.Dim("/memory show NAME shows one. The notes are files in " + dir + ": change or delete a file to change what the agent knows."))
	default:
		r.fail("Use: /memory, /memory show NAME, or /memory search WORDS")
	}
	return false
}

// firstLine is the first line of a note that is text: not empty, not a
// heading mark and not front matter.
func firstLine(text string) string {
	inFront := false
	for i, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "---" && (i == 0 || inFront) {
			inFront = !inFront
			continue
		}
		if inFront || line == "" {
			continue
		}
		return strings.TrimSpace(strings.TrimLeft(line, "#"))
	}
	return ""
}

func (r *REPL) loadSession(id string) {
	found, err := r.ws.UseSession(id)
	switch {
	case err != nil:
		r.fail(err.Error())
	case !found:
		r.fail("No conversation, or more than one, starts with " + id + ". /session list shows them.")
	default:
		r.last = ""
		r.say(fmt.Sprintf("Continuing %s (%d turns). /history shows it.", r.ws.Session, len(r.ws.Turns(r.ws.Session))))
	}
}

// listSessions shows the conversations of the folder, the last used first.
func (r *REPL) listSessions(max int) []agent.SessionInfo {
	sessions := r.ws.Sessions()
	if len(sessions) == 0 {
		r.say("No conversation of this folder has a turn yet.")
		return nil
	}
	if max > 0 && len(sessions) > max {
		sessions = sessions[:max]
	}
	for i, s := range sessions {
		mark := " "
		if s.ID == r.ws.Session {
			mark = "*"
		}
		first := clip(strings.Join(strings.Fields(s.First), " "), 56)
		r.say(fmt.Sprintf(" %s%2d  %s  %2d turns  %s  %s", mark, i+1, s.Updated.Local().Format("2006-01-02 15:04"), s.Turns, first, r.opts.Style.Dim(s.ID)))
	}
	return sessions
}

// pickSession lists the conversations and continues the one that the user picks.
func (r *REPL) pickSession() {
	sessions := r.listSessions(pickCount)
	if len(sessions) == 0 {
		return
	}
	number, text := r.choose("Number to continue (Enter stays in this one): ", len(sessions))
	switch {
	case number > 0:
		r.loadSession(sessions[number-1].ID)
	case text != "":
		r.loadSession(text)
	}
}

func (r *REPL) cmdSession(args string) bool {
	fields := strings.Fields(args)
	switch {
	case len(fields) == 0:
		r.pickSession()
	case len(fields) == 1 && fields[0] == "list":
		if len(r.listSessions(0)) > 0 {
			r.say(r.opts.Style.Dim("/session load ID continues one. The start of an ID is enough."))
		}
	case len(fields) == 2 && fields[0] == "load":
		r.loadSession(fields[1])
	default:
		r.fail("Use: /session, /session list, or /session load ID")
	}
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
