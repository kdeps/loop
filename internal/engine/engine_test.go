package engine

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kdeps/loop/internal/agent"
	"github.com/kdeps/loop/internal/config"
)

func TestEnvSetsTheFolderAndTheMode(t *testing.T) {
	ws := &agent.Workspace{Dir: "/work/app"}
	cfg := config.Default()
	env := strings.Join(Env(ws, cfg, "A=b"), "\n")
	for _, want := range []string{"KDEPS_WORKSPACE_ROOT=/work/app", "KDEPS_PERMISSION_MODE=workspace-write", "A=b"} {
		if !strings.Contains(env, want) {
			t.Errorf("the environment lacks %s", want)
		}
	}
}

func TestLastErrors(t *testing.T) {
	got := string(lastErrors([]byte("[1/5] Parsing\n  Loaded\nError: no model\nError: 1 line failed\n")))
	if got != "Error: no model\nError: 1 line failed\n" {
		t.Errorf("got %q", got)
	}
	long := strings.Repeat("line\n", 40)
	if n := strings.Count(string(lastErrors([]byte(long))), "\n"); n != 15 {
		t.Errorf("want the last 15 lines, got %d", n)
	}
}

func TestToolLine(t *testing.T) {
	m := toolLine.FindStringSubmatch(`  tool: "list_files"  duration_ms: 33  request_id: "3ec2"`)
	if m == nil || m[1] != "list_files" || m[2] != "33" {
		t.Fatalf("got %v", m)
	}
	if toolLine.MatchString(`  actionID: "agent"  duration_ms: 60`) {
		t.Fatal("a line of a step is not a tool call")
	}
}

func TestFindNamesTheInstallCommand(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	_, err := Find(config.Default())
	if err == nil || !strings.Contains(err.Error(), "install") {
		t.Fatalf("want an error with the install command, got %v", err)
	}
	if !strings.Contains(InstallHint("windows"), "install.ps1") {
		t.Fatal("the hint for Windows names the PowerShell script")
	}
}

func TestApprovalLineAndQuestion(t *testing.T) {
	m := approvalLine.FindStringSubmatch(`  approval: "write_file"  see: "kdeps approve"  approve: "kdeps approve apt-1"  reject: "kdeps reject apt-1"`)
	if m == nil || m[1] != "write_file" || m[2] != "apt-1" {
		t.Fatalf("got %v", m)
	}
	list := "Waiting for a person:\n  apt-1  write_file: Run write_file path=new.txt?  (6s ago, /tmp/ws)\n  4242/apt-2  bash_exec: Run bash_exec command=ls?  (1s ago, /x)\n\nApprove: kdeps approve apt-1\n"
	if got := question(list, "apt-1"); got != "Run write_file path=new.txt?" {
		t.Errorf("got %q", got)
	}
	if got := question(list, "apt-2"); got != "Run bash_exec command=ls?" {
		t.Errorf("got %q", got)
	}
	if got := question(list, "apt-9"); got != "" {
		t.Errorf("got %q", got)
	}
}

func TestExplainAddsTheLoggedCause(t *testing.T) {
	s := &Server{}
	s.total = 3
	s.lines = []string{
		`10:13:27.758 [ERROR] workflow execution failed`,
		`  error: "resource execution failed for agent: no model \"x\" configured"  path: "/api/v1/chat"  request_id: "abc"  next: "run again"`,
		`  error: "another request"  request_id: "other"`,
	}
	ev, id := answerEvent([]byte(`{"success":false,"error":{"message":"Step agent failed"},"meta":{"requestID":"abc"}}`))
	if got := s.explain(0, ev, id); got.Name != "error" || got.Text != `Step agent failed: no model "x" configured` {
		t.Errorf("got %+v", got)
	}
	// No line for the request: the message of kdeps stays.
	if got := s.explain(3, Event{"error", "Internal server error"}, "unknown"); got.Text != "Internal server error" {
		t.Errorf("got %+v", got)
	}
	// A panic has no request id: the error logged after the request began.
	s.lines = append(s.lines, `  error: "runtime error: index out of range"  stack: "..."`)
	s.total++
	if got := s.explain(3, Event{"error", "Internal server error"}, ""); got.Text != "Internal server error: runtime error: index out of range" {
		t.Errorf("got %+v", got)
	}
	if got := s.explain(0, Event{"done", "fine"}, "abc"); got.Text != "fine" {
		t.Errorf("got %+v", got)
	}
}

func TestLacksCompact(t *testing.T) {
	old := errors.New("kdeps stopped:\nError: resources/agent.yaml:20:5: chat.loop: Additional property compact is not allowed\n")
	if !LacksCompact(old) {
		t.Error("what a kdeps from before loop.compact says must count")
	}
	for _, err := range []error{nil, errors.New("kdeps stopped:\nError: no model configured"), errors.New("Additional property turns is not allowed")} {
		if LacksCompact(err) {
			t.Errorf("%v is not about loop.compact", err)
		}
	}
}

func TestCompact(t *testing.T) {
	var body map[string]any
	reply := `{"success":true,"data":{"message":{"content":"## Goal\nShip it.\n"}}}`
	kdeps := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body = nil
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(reply))
	}))
	defer kdeps.Close()
	s := &Server{URL: kdeps.URL, Token: "t"}

	if _, err := s.Compact(context.Background(), "one"); !errors.Is(err, ErrNoCompact) || body != nil {
		t.Fatalf("an older kdeps must get no request: %v %v", err, body)
	}
	s.SetCompact(true)
	summary, err := s.Compact(context.Background(), "one")
	if err != nil || summary != "## Goal\nShip it." {
		t.Fatalf("got %q, %v", summary, err)
	}
	if body["compact"] != true || body["session"] != "one" || body["message"] != "" {
		t.Errorf("the request: %v", body)
	}
	reply = `{"success":false,"error":{"message":"Step agent failed"}}`
	if _, err := s.Compact(context.Background(), "one"); err == nil || !strings.Contains(err.Error(), "Step agent failed") {
		t.Errorf("a failure of kdeps must be an error, got %v", err)
	}
}

func TestServerSeesThatKdepsHasNoModel(t *testing.T) {
	s := &Server{}
	s.read(strings.NewReader("Starting the workflow\n  - Starting auto (the first start downloads it)...\n"))
	if s.NoModel() {
		t.Error("no model before kdeps said so")
	}
	s.read(strings.NewReader(`  - auto did not start: model auto: llamafile "auto" not found in cache` + "\n"))
	if !s.NoModel() {
		t.Error("kdeps said that auto did not start")
	}
	s = &Server{}
	s.read(strings.NewReader("19:21:40.781 [ WARN] this chat with loop: runs on pybot, a rule-based chatbot.\n"))
	if !s.NoModel() {
		t.Error("kdeps said that the chat runs on pybot")
	}
}

func TestServerKeepsWhyTheModelDidNotStart(t *testing.T) {
	s := &Server{}
	s.read(strings.NewReader("  - llama3.2 did not start: model llama3.2: failed to download model\n  - other did not start: later\n"))
	if got := s.ModelProblem(); got != "model llama3.2: failed to download model" || s.NoModel() {
		t.Errorf("problem %q, no model %v", got, s.NoModel())
	}
	// No model for auto is not a problem of a named model.
	s = &Server{}
	s.read(strings.NewReader(`  - auto did not start: model auto: llamafile "auto" not found in cache` + "\n"))
	if s.ModelProblem() != "" {
		t.Errorf("problem %q", s.ModelProblem())
	}
}
