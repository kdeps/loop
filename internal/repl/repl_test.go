package repl

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kdeps/loop/internal/agent"
	"github.com/kdeps/loop/internal/config"
	"github.com/kdeps/loop/internal/engine"
)

// lines is a LineReader that gives fixed lines and then the end.
type lines struct{ rest []string }

func (l *lines) SetPrompt(string) {}
func (l *lines) Readline() (string, error) {
	if len(l.rest) == 0 {
		return "", io.EOF
	}
	line := l.rest[0]
	l.rest = l.rest[1:]
	if line == "^C" {
		return "", ErrInterrupt
	}
	return line, nil
}

// fakeAgent answers each request with its text, and records the requests.
type fakeAgent struct {
	asked   []string
	files   []string
	session []string
	stopped int
	answer  func(message string) engine.Event
	tools   chan engine.Tool
	asks    chan engine.Approval
	answers []string
	release chan struct{} // when set, Ask waits for an answer first
	// noCompact is a kdeps from before loop.compact. summary and
	// compactErr are what Compact gives; compacted are its sessions.
	noCompact  bool
	summary    string
	compactErr error
	compacted  []string
	noModel    bool
}

func (f *fakeAgent) CanCompact() bool { return !f.noCompact }
func (f *fakeAgent) Compact(_ context.Context, session string) (string, error) {
	f.compacted = append(f.compacted, session)
	return f.summary, f.compactErr
}

func (f *fakeAgent) NoModel() bool { return f.noModel }

func (f *fakeAgent) Ask(_ context.Context, session, message string, files []string, events chan<- engine.Event) {
	f.asked = append(f.asked, message)
	f.files = append(f.files, files...)
	f.session = append(f.session, session)
	if f.release != nil {
		<-f.release
	}
	events <- engine.Event{Name: "text", Text: "pre"}
	if f.answer != nil {
		events <- f.answer(message)
	} else {
		events <- engine.Event{Name: "done", Text: "You said: **" + message + "**"}
	}
	close(events)
}
func (f *fakeAgent) Tools() (<-chan engine.Tool, func())         { return f.tools, func() {} }
func (f *fakeAgent) Approvals() (<-chan engine.Approval, func()) { return f.asks, func() {} }
func (f *fakeAgent) Question(context.Context, string) string     { return "Run write_file path=new.txt?" }
func (f *fakeAgent) Answer(_ context.Context, id string, allow bool) error {
	f.answers = append(f.answers, fmt.Sprintf("%s=%v", id, allow))
	if f.release != nil {
		f.release <- struct{}{}
	}
	return nil
}
func (f *fakeAgent) Stop() { f.stopped++ }

type chat struct {
	agent   *fakeAgent
	started []config.Config
	out     bytes.Buffer
	opts    Options
}

func newChat(t *testing.T, input ...string) *chat {
	t.Helper()
	home := t.TempDir()
	ws, err := agent.Open(home, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	c := &chat{agent: &fakeAgent{tools: make(chan engine.Tool, 4)}}
	c.opts = Options{
		Home: home, Workspace: ws, Config: config.Default(), Version: "test",
		In: &lines{rest: input}, Out: &c.out,
		Start: func(_ *agent.Workspace, cfg config.Config, _ func(string)) (Backend, error) {
			if cfg.Model == "broken" {
				return nil, errors.New("kdeps does not know the model broken")
			}
			c.started = append(c.started, cfg)
			return c.agent, nil
		},
		Shell: func(_ context.Context, _, line string) (string, error) { return "output of " + line + "\n", nil },
		Copy:  func(string) error { return nil },
		Edit:  func(string) (string, error) { return "from the editor\n", nil },
	}
	return c
}

func (c *chat) run(t *testing.T) string {
	t.Helper()
	if err := Run(c.opts); err != nil {
		t.Fatal(err)
	}
	return c.out.String()
}

func TestARequestGetsItsAnswer(t *testing.T) {
	c := newChat(t, "hello", "", "a line \\", "that goes on")
	c.agent.tools <- engine.Tool{Name: "list_files", Millis: 12}
	out := c.run(t)
	if len(c.agent.asked) != 2 || c.agent.asked[0] != "hello" || c.agent.asked[1] != "a line \nthat goes on" {
		t.Errorf("asked %q", c.agent.asked)
	}
	for _, want := range []string{"You said: hello", "✓ list_files  12 ms"} {
		if !strings.Contains(out, want) {
			t.Errorf("the output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "pre") {
		t.Errorf("the preview text must not print:\n%s", out)
	}
	turns := c.opts.Workspace.Turns(c.opts.Workspace.Session)
	if len(turns) != 2 || turns[0].Answer == "" || len(turns[0].Tools) != 1 {
		t.Errorf("kept turns: %+v", turns)
	}
	if c.agent.stopped != 1 {
		t.Errorf("kdeps must stop when the chat ends, stopped %d times", c.agent.stopped)
	}
}

func TestCommands(t *testing.T) {
	c := newChat(t, "/help", "/status", "/tools", "/nope", "/mod", "/quit", "not reached")
	out := c.run(t)
	for _, want := range []string{"/model default <name>", "! <command>", "permission    workspace-write", "read_file, edit_file", "No command /nope.", "Did you mean /model?"} {
		if !strings.Contains(out, want) {
			t.Errorf("the output lacks %q:\n%s", want, out)
		}
	}
	if len(c.agent.asked) != 0 {
		t.Errorf("a command is not a request: %q", c.agent.asked)
	}
}

func TestAPathIsARequestNotACommand(t *testing.T) {
	c := newChat(t, "/etc/hosts has what in it?")
	c.run(t)
	if len(c.agent.asked) != 1 {
		t.Errorf("asked %q", c.agent.asked)
	}
}

func TestNewAndSession(t *testing.T) {
	c := newChat(t, "first", "/new", "second", "/session list")
	first := c.opts.Workspace.Session
	out := c.run(t)
	if c.agent.session[0] != first || c.agent.session[1] == first {
		t.Errorf("/new must change the conversation: %q", c.agent.session)
	}
	if !strings.Contains(out, " 1 turns  first") || !strings.Contains(out, "* 1  ") {
		t.Errorf("/session must list both and mark the current one:\n%s", out)
	}

	again := newChat(t, "/session load "+first, "third", "/history")
	again.opts.Home, again.opts.Workspace = c.opts.Home, c.opts.Workspace
	out = again.run(t)
	if again.agent.session[0] != first {
		t.Errorf("/session load must go back to the first conversation, got %q", again.agent.session)
	}
	if !strings.Contains(out, "loop> first") || !strings.Contains(out, "You said: third") {
		t.Errorf("/history must show the conversation:\n%s", out)
	}
}

func TestModelRestartsKdepsAndKeepsTheOldOneOnFailure(t *testing.T) {
	c := newChat(t, "/model", "/model qwen3 ollama", "/model broken", "/model default qwen3", "hi")
	out := c.run(t)
	if len(c.started) != 3 || c.started[1].Model != "qwen3" || c.started[1].Backend != "ollama" || c.started[2].Model != "qwen3" {
		t.Errorf("starts: %+v", c.started)
	}
	for _, want := range []string{"Model: auto", "The model is now qwen3", "kdeps does not know the model broken", "starts with the model qwen3"} {
		if !strings.Contains(out, want) {
			t.Errorf("the output lacks %q:\n%s", want, out)
		}
	}
	if cfg, _ := config.Load(c.opts.Home); cfg.Model != "qwen3" {
		t.Errorf("/model default must save the model, got %q", cfg.Model)
	}
	if len(c.agent.asked) != 1 {
		t.Errorf("the chat must go on after a failed switch")
	}
}

func TestPermissionIsSaved(t *testing.T) {
	c := newChat(t, "/permission", "/permission read-only", "/permission yolo")
	out := c.run(t)
	if len(c.started) != 2 || c.started[1].Mode != config.ModeReadOnly {
		t.Errorf("starts: %+v", c.started)
	}
	if cfg, _ := config.Load(c.opts.Home); cfg.Mode != config.ModeReadOnly {
		t.Errorf("the permission must be saved, got %q", cfg.Mode)
	}
	for _, want := range []string{"Permission: workspace-write", `mode "yolo"`} {
		if !strings.Contains(out, want) {
			t.Errorf("the output lacks %q:\n%s", want, out)
		}
	}
}

func TestShellLines(t *testing.T) {
	c := newChat(t, "!! ls", "! make test")
	out := c.run(t)
	if !strings.Contains(out, "output of ls") {
		t.Errorf("the output of the command must show:\n%s", out)
	}
	if len(c.agent.asked) != 1 || !strings.Contains(c.agent.asked[0], "make test") || !strings.Contains(c.agent.asked[0], "output of make test") {
		t.Errorf("! tells the agent, !! does not: %q", c.agent.asked)
	}
}

func TestFileRefsEditorAndCopy(t *testing.T) {
	c := newChat(t, "explain @notes.txt", "/editor", "/copy")
	os.WriteFile(filepath.Join(c.opts.Workspace.Dir, "notes.txt"), []byte("remember the milk\n"), 0o600)
	copied := ""
	c.opts.Copy = func(text string) error { copied = text; return nil }
	c.run(t)
	if !strings.Contains(c.agent.asked[0], "remember the milk") || c.agent.asked[1] != "from the editor" {
		t.Errorf("asked %q", c.agent.asked)
	}
	if copied != "You said: **from the editor**" {
		t.Errorf("copied %q", copied)
	}
	// The kept turn has what the user typed, not the text of the file.
	if turns := c.opts.Workspace.Turns(c.opts.Workspace.Session); turns[0].Message != "explain @notes.txt" {
		t.Errorf("kept %q", turns[0].Message)
	}
}

func TestAnErrorOfTheAgentKeepsTheChat(t *testing.T) {
	c := newChat(t, "one", "two")
	c.agent.answer = func(string) engine.Event {
		return engine.Event{Name: "error", Text: "no model configured for backend openai"}
	}
	out := c.run(t)
	if len(c.agent.asked) != 2 || !strings.Contains(out, "/model ministral3") {
		t.Errorf("asked %d, output:\n%s", len(c.agent.asked), out)
	}
}

func TestTwoInterruptsLeave(t *testing.T) {
	c := newChat(t, "^C", "hello", "^C", "^C", "not reached")
	out := c.run(t)
	if len(c.agent.asked) != 1 || !strings.Contains(out, "Press Ctrl+C again") {
		t.Errorf("asked %q:\n%s", c.agent.asked, out)
	}
}

func TestAFailedStartIsAnError(t *testing.T) {
	c := newChat(t)
	c.opts.Config.Model = "broken"
	if err := Run(c.opts); err == nil {
		t.Fatal("want the error of kdeps")
	}
}

func TestModelPicker(t *testing.T) {
	c := newChat(t, "/model", "2", "/model", "", "/model", "9", "/model list mini", "/model", "gpt-x openai")
	c.opts.Models = func() ([]Model, error) {
		return []Model{{"llama3.1", "8B parameters, 5.2 GB"}, {"ministral3", "3B parameters, 3.2 GB"}}, nil
	}
	out := c.run(t)
	if len(c.started) != 3 || c.started[1].Model != "ministral3" || c.started[2].Model != "gpt-x" || c.started[2].Backend != "openai" {
		t.Errorf("starts: %+v", c.started)
	}
	for _, want := range []string{" 1  llama3.1", "3B parameters, 3.2 GB", "Type a number from 1 to 2."} {
		if !strings.Contains(out, want) {
			t.Errorf("the output lacks %q:\n%s", want, out)
		}
	}
}

func TestSessionPickerAndResume(t *testing.T) {
	c := newChat(t, "first", "/new", "second")
	first := c.opts.Workspace.Session
	c.run(t)

	again := newChat(t, "2", "third", "/session", "", "/session load nope")
	again.opts.Home, again.opts.Workspace, again.opts.Resume = c.opts.Home, c.opts.Workspace, true
	out := again.run(t)
	if len(again.agent.session) != 1 || again.agent.session[0] != first {
		t.Errorf("--resume and 2 must continue the older conversation %s, got %q", first, again.agent.session)
	}
	if !strings.Contains(out, "No conversation, or more than one, starts with nope") {
		t.Errorf("output:\n%s", out)
	}
}

func TestAPictureIsAttached(t *testing.T) {
	c := newChat(t, "what is in @shot.png?")
	path := filepath.Join(c.opts.Workspace.Dir, "shot.png")
	os.WriteFile(path, []byte{0x89, 'P', 'N', 'G'}, 0o600)
	c.run(t)
	if len(c.agent.files) != 1 || c.agent.files[0] != path || c.agent.asked[0] != "what is in shot.png?" {
		t.Errorf("files %q, asked %q", c.agent.files, c.agent.asked)
	}
}

func TestParseModels(t *testing.T) {
	table := "TYPE   ALIAS     PARAMS   QUANT    SIZE       DOWNLOADS   URL\n----   -----     ------   -----    ----       ---------   ---\n" +
		"LF     olmo7     7B       Q4_K_M   4.5 GB     1k          https://x/a\n" +
		"LF     gemma2    2B       Q4_K_M   2.0 GB     4k          https://x/b\n"
	models := parseModels(table)
	if len(models) != 2 || models[0].Name != "gemma2" || models[0].About != "2B parameters, 2.0 GB" {
		t.Errorf("got %+v", models)
	}
}

func TestSettingsCommandsRestartAndSave(t *testing.T) {
	c := newChat(t, "/thinking", "/thinking high", "/thinking loud", "/context 32k", "/context tiny", "/judges on", "/judges", "/context auto")
	out := c.run(t)
	if len(c.started) != 5 {
		t.Fatalf("want a start and 4 restarts, got %d:\n%s", len(c.started), out)
	}
	last := c.started[4]
	if last.Thinking != "high" || last.ContextLength != 0 || !last.Judges || c.started[2].ContextLength != 32768 {
		t.Errorf("starts: %+v", c.started)
	}
	cfg, err := config.Load(c.opts.Home)
	if err != nil || cfg.Thinking != "high" || cfg.ContextLength != 0 || !cfg.Judges {
		t.Errorf("saved: %+v %v", cfg, err)
	}
	for _, want := range []string{"Thinking: auto", `thinking "loud"`, "Context: 32768 tokens.", "Use: /context SIZE", "Judges: on: kdeps picks"} {
		if !strings.Contains(out, want) {
			t.Errorf("the output lacks %q:\n%s", want, out)
		}
	}
}

func TestMemory(t *testing.T) {
	c := newChat(t, "/memory", "/memory search TABS", "/memory show style", "/memory show nope")
	c.opts.NotesDir = t.TempDir()
	os.WriteFile(filepath.Join(c.opts.NotesDir, "style-guide.md"), []byte("---\ntype: fact\n---\n# Style\nUse tabs in Go files.\n"), 0o600)
	os.WriteFile(filepath.Join(c.opts.NotesDir, "deploy.md"), []byte("Deploy with make ship.\n"), 0o600)
	out := c.run(t)
	for _, want := range []string{"deploy", "Deploy with make ship.", "style-guide", "Use tabs in Go files.", "No note starts with nope"} {
		if !strings.Contains(out, want) {
			t.Errorf("the output lacks %q:\n%s", want, out)
		}
	}
	if strings.Count(out, "Deploy with make ship.") != 1 {
		t.Errorf("the search for tabs must not show the deploy note:\n%s", out)
	}

	empty := newChat(t, "/memory")
	empty.opts.NotesDir = t.TempDir()
	if out := empty.run(t); !strings.Contains(out, "remembers nothing") {
		t.Errorf("output:\n%s", out)
	}
}

func TestAToolCallThatWaitsAsksTheUser(t *testing.T) {
	for answer, want := range map[string]string{"y": "apt-1=true", "": "apt-1=false", "maybe": "apt-1=false"} {
		c := newChat(t, "write it", answer)
		c.agent.asks = make(chan engine.Approval, 1)
		c.agent.release = make(chan struct{}, 1)
		c.agent.asks <- engine.Approval{ID: "apt-1", Tool: "write_file"}
		out := c.run(t)
		if len(c.agent.answers) != 1 || c.agent.answers[0] != want {
			t.Errorf("answer %q: got %q, want %s", answer, c.agent.answers, want)
		}
		if (want == "apt-1=false") != strings.Contains(out, "Refused.") {
			t.Errorf("answer %q:\n%s", answer, out)
		}
	}
}

func TestSkills(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	c := newChat(t, "/skills", "/review the last commit", "/nosuch")
	skill := filepath.Join(c.opts.Workspace.Dir, ".kdeps", "skills", "review", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(skill), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(skill, []byte("---\ndescription: How to review.\n---\nCheck errors first.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out := c.run(t)
	if !strings.Contains(out, "/review") || !strings.Contains(out, "How to review.") {
		t.Errorf("/skills does not list the skill:\n%s", out)
	}
	if len(c.agent.asked) != 1 {
		t.Fatalf("asked %q", c.agent.asked)
	}
	sent := c.agent.asked[0]
	for _, want := range []string{`Follow the skill "review"`, filepath.Dir(skill), "Check errors first.", "the last commit"} {
		if !strings.Contains(sent, want) {
			t.Errorf("the request has no %q:\n%s", want, sent)
		}
	}
	if turns := c.opts.Workspace.Turns(c.opts.Workspace.Session); len(turns) != 1 || turns[0].Message != "/review the last commit" {
		t.Errorf("turns %+v", turns)
	}
	if !strings.Contains(out, "No command /nosuch") {
		t.Errorf("no error for /nosuch:\n%s", out)
	}
}

func TestNoSkills(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	c := newChat(t, "/skills")
	if out := c.run(t); !strings.Contains(out, "No skills.") || len(c.started) != 1 {
		t.Errorf("out:\n%s\nstarted %d", out, len(c.started))
	}
}

func TestCompact(t *testing.T) {
	c := newChat(t, "/compact")
	c.agent.summary = "## Goal\nShip **it**."
	out := c.run(t)
	if len(c.agent.compacted) != 1 || c.agent.compacted[0] != c.opts.Workspace.Session {
		t.Errorf("compacted %q, want the current conversation", c.agent.compacted)
	}
	for _, want := range []string{"Ship it.", "in the place of the older turns"} {
		if !strings.Contains(out, want) {
			t.Errorf("the output lacks %q:\n%s", want, out)
		}
	}
	if len(c.agent.asked) != 0 {
		t.Errorf("/compact must not send a request, sent %q", c.agent.asked)
	}

	c = newChat(t, "/compact")
	if out = c.run(t); !strings.Contains(out, "Nothing to make shorter") {
		t.Errorf("a short conversation:\n%s", out)
	}

	c = newChat(t, "/compact", "hello")
	c.agent.compactErr = errors.New("the model is down")
	out = c.run(t)
	if !strings.Contains(out, "The conversation is as it was: the model is down") || !strings.Contains(out, "You said: hello") {
		t.Errorf("a failed summary must keep the chat:\n%s", out)
	}
}

func TestCompactWithAnOlderKdeps(t *testing.T) {
	c := newChat(t, "/compact", "hello")
	c.agent.noCompact = true
	out := c.run(t)
	if len(c.agent.compacted) != 0 {
		t.Errorf("loop must not ask an older kdeps to compact")
	}
	for _, want := range []string{"too old for /compact", "kdeps upgrade", "You said: hello"} {
		if !strings.Contains(out, want) {
			t.Errorf("the output lacks %q:\n%s", want, out)
		}
	}
}

func TestPlan(t *testing.T) {
	c := newChat(t, "/plan", "/plan on", "/plan", "add a test for the parser", "go on", "/plan off", "rename the parser package", "/plan loud")
	out := c.run(t)
	asked := c.agent.asked
	if len(asked) != 6 {
		t.Fatalf("want a plan and the work, a short request, a request, and a plan and the work for /plan loud; got %d: %q", len(asked), asked)
	}
	if !strings.HasPrefix(asked[0], planRequest) || !strings.HasSuffix(asked[0], "add a test for the parser") || asked[1] != planCarryOut {
		t.Errorf("the planned request: %q", asked[:2])
	}
	if asked[2] != "go on" || asked[3] != "rename the parser package" {
		t.Errorf("a short request and a request with /plan off get no plan: %q", asked[2:4])
	}
	if !strings.HasSuffix(asked[4], "loud") || asked[5] != planCarryOut {
		t.Errorf("/plan with a request plans that request: %q", asked[4:])
	}
	for _, want := range []string{"Plan: off: /plan on", "Plan: on. loop keeps it", "Plan: on: the agent writes a plan", "Plan first.", "Now the work.", "Plan: off. loop keeps it"} {
		if !strings.Contains(out, want) {
			t.Errorf("the output lacks %q:\n%s", want, out)
		}
	}
	if len(c.started) != 1 {
		t.Errorf("/plan must not restart kdeps, started %d times", len(c.started))
	}
	if cfg, err := config.Load(c.opts.Home); err != nil || cfg.Plan {
		t.Errorf("saved: %+v %v", cfg, err)
	}
	// The conversation shows the request, not the words that loop adds.
	turns := c.opts.Workspace.Turns(c.opts.Workspace.Session)
	if len(turns) != 6 || turns[0].Message != "add a test for the parser" || turns[1].Message != planCarryOutShown {
		t.Errorf("kept turns: %+v", turns)
	}
}

func TestAPlanThatFailsIsNotCarriedOut(t *testing.T) {
	c := newChat(t, "add a test for the parser")
	c.opts.Config.Plan = true
	c.agent.answer = func(string) engine.Event { return engine.Event{Name: "error", Text: "the model is down"} }
	out := c.run(t)
	if len(c.agent.asked) != 1 || strings.Contains(out, "Now the work.") {
		t.Errorf("asked %q:\n%s", c.agent.asked, out)
	}
}

func TestFirstRunAsksForAModel(t *testing.T) {
	c := newChat(t, "1", "hello")
	c.agent.noModel = true
	out := c.run(t)
	if !strings.Contains(out, "loop has no model yet") || !strings.Contains(out, "qwen3.5:4b") {
		t.Errorf("no question:\n%s", out)
	}
	if len(c.started) != 2 || c.started[1].Model != "qwen3.5:4b" {
		t.Fatalf("started %+v", c.started)
	}
	if cfg, err := config.Load(c.opts.Home); err != nil || cfg.Model != "qwen3.5:4b" {
		t.Errorf("saved %q, %v", cfg.Model, err)
	}
	if len(c.agent.asked) != 1 || c.agent.asked[0] != "hello" {
		t.Errorf("asked %q", c.agent.asked)
	}

	// Enter goes on without a model, and a name with a backend sets both.
	c = newChat(t, "", "claude-sonnet-5-5 anthropic")
	c.agent.noModel = true
	if out := c.run(t); !strings.Contains(out, "No model chosen") || len(c.started) != 1 || len(c.agent.asked) != 1 {
		t.Errorf("Enter: started %d, asked %q\n%s", len(c.started), c.agent.asked, out)
	}
	c = newChat(t, "claude-sonnet-5-5 anthropic")
	c.agent.noModel = true
	c.run(t)
	if len(c.started) != 2 || c.started[1].Model != "claude-sonnet-5-5" || c.started[1].Backend != "anthropic" {
		t.Errorf("started %+v", c.started)
	}

	// A model that the user named is never questioned.
	c = newChat(t, "hello")
	c.agent.noModel = true
	c.opts.Config.Model = "ministral3"
	if out := c.run(t); strings.Contains(out, "no model yet") {
		t.Errorf("asked with a model set:\n%s", out)
	}
}
