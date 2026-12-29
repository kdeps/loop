package window

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kdeps/loop/internal/agent"
	"github.com/kdeps/loop/internal/config"
	"github.com/kdeps/loop/internal/engine"
)

// fakeKdeps answers the chat route as kdeps does.
func fakeKdeps(t *testing.T, handler http.HandlerFunc) *engine.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer key" {
			t.Errorf("loop sent no token to kdeps")
		}
		handler(w, r)
	}))
	t.Cleanup(server.Close)
	return &engine.Server{URL: server.URL, Token: "key"}
}

func testApp(t *testing.T, kdeps *engine.Server) (*App, *httptest.Server) {
	t.Helper()
	home := t.TempDir()
	ws, err := agent.Open(home, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	app := &App{
		opts:  Options{Home: home, Config: config.Default(), Version: "test"},
		token: "secret", quit: make(chan struct{}),
		ws: ws, server: kdeps, ready: kdeps != nil,
	}
	page := httptest.NewServer(app.Handler())
	t.Cleanup(page.Close)
	return app, page
}

func call(t *testing.T, method, url, token, body string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("X-Loop-Token", token)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(data)
}

func TestTheAPINeedsTheSecretOfThisRun(t *testing.T) {
	_, page := testApp(t, nil)
	for _, path := range []string{"/api/state", "/api/history", "/api/alive"} {
		if status, _ := call(t, "GET", page.URL+path, "", ""); status != http.StatusUnauthorized {
			t.Errorf("GET %s with no secret: %d", path, status)
		}
	}
	for _, path := range []string{"/api/chat", "/api/new", "/api/workspace", "/api/quit", "/api/browse"} {
		if status, _ := call(t, "POST", page.URL+path, "wrong", `{}`); status != http.StatusUnauthorized {
			t.Errorf("POST %s with a wrong secret: %d", path, status)
		}
		// The secret in the address does not count for a request that changes something.
		if status, _ := call(t, "POST", page.URL+path+"?t=secret", "", `{}`); status != http.StatusUnauthorized {
			t.Errorf("POST %s with the secret in the address: %d", path, status)
		}
	}
	if status, body := call(t, "GET", page.URL+"/api/state", "secret", ""); status != http.StatusOK || !strings.Contains(body, `"version":"test"`) {
		t.Errorf("state with the secret: %d %s", status, body)
	}
}

func TestOtherHostNamesAreRefused(t *testing.T) {
	_, page := testApp(t, nil)
	req, _ := http.NewRequest("GET", page.URL+"/", nil)
	req.Host = "attacker.example"
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("want 403 for another host name, got %d", resp.StatusCode)
	}
}

func TestThePageIsServed(t *testing.T) {
	_, page := testApp(t, nil)
	for _, path := range []string{"/", "/app.js", "/style.css"} {
		if status, body := call(t, "GET", page.URL+path, "", ""); status != http.StatusOK || body == "" {
			t.Errorf("GET %s: %d", path, status)
		}
	}
}

func TestChatStreamsTheAnswerAndKeepsIt(t *testing.T) {
	kdeps := fakeKdeps(t, func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["message"] != "hello" || body["session"] == "" {
			t.Errorf("kdeps got %v", body)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "event: text\ndata: {\"actionId\":\"agent\",\"text\":\"Hi\"}\n\n")
		io.WriteString(w, "event: restart\ndata: {\"actionId\":\"agent\"}\n\n")
		io.WriteString(w, "event: text\ndata: {\"actionId\":\"agent\",\"text\":\"Hello\"}\n\n")
		io.WriteString(w, "event: done\ndata: {\"success\":true,\"data\":{\"message\":{\"content\":\"Hello there.\"}}}\n\n")
	})
	app, page := testApp(t, kdeps)
	status, body := call(t, "POST", page.URL+"/api/chat", "secret", `{"message":" hello "}`)
	if status != http.StatusOK {
		t.Fatalf("status %d: %s", status, body)
	}
	want := "event: text\ndata: {\"text\":\"Hi\"}\n\n" +
		"event: restart\ndata: {\"text\":\"\"}\n\n" +
		"event: text\ndata: {\"text\":\"Hello\"}\n\n" +
		"event: done\ndata: {\"text\":\"Hello there.\"}\n\n"
	if body != want {
		t.Errorf("stream:\n%s\nwant:\n%s", body, want)
	}
	turns := app.ws.Turns(app.ws.Session)
	if len(turns) != 1 || turns[0].Message != "hello" || turns[0].Answer != "Hello there." {
		t.Errorf("transcript: %+v", turns)
	}
	if app.busy {
		t.Error("the app is still busy after the answer")
	}
}

func TestChatReportsAFailureOfKdeps(t *testing.T) {
	kdeps := fakeKdeps(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		io.WriteString(w, `{"success":false,"error":{"message":"no model configured"}}`)
	})
	app, page := testApp(t, kdeps)
	_, body := call(t, "POST", page.URL+"/api/chat", "secret", `{"message":"hello"}`)
	if !strings.Contains(body, "event: error") || !strings.Contains(body, "no model configured") {
		t.Errorf("stream: %s", body)
	}
	if turns := app.ws.Turns(app.ws.Session); len(turns) != 1 || turns[0].Error == "" {
		t.Errorf("transcript: %+v", turns)
	}
}

func TestChatBeforeKdepsIsReady(t *testing.T) {
	_, page := testApp(t, nil)
	if status, _ := call(t, "POST", page.URL+"/api/chat", "secret", `{"message":"hello"}`); status != http.StatusServiceUnavailable {
		t.Errorf("want 503, got %d", status)
	}
	if status, _ := call(t, "POST", page.URL+"/api/chat", "secret", `{"message":"  "}`); status != http.StatusBadRequest {
		t.Errorf("want 400 for an empty message, got %d", status)
	}
}

func TestNewStartsAnEmptyConversation(t *testing.T) {
	app, page := testApp(t, nil)
	app.ws.AppendTurn(agent.Turn{Message: "old"})
	old := app.ws.Session
	if status, _ := call(t, "POST", page.URL+"/api/new", "secret", `{}`); status != http.StatusOK {
		t.Fatalf("status %d", status)
	}
	if app.ws.Session == old || len(app.ws.Turns(app.ws.Session)) != 0 {
		t.Errorf("the conversation did not change")
	}
}

func TestWorkspaceNeedsAFullPath(t *testing.T) {
	_, page := testApp(t, nil)
	if status, _ := call(t, "POST", page.URL+"/api/workspace", "secret", `{"dir":"relative/path"}`); status != http.StatusBadRequest {
		t.Errorf("want 400, got %d", status)
	}
}

func TestAskStopsWithTheCaller(t *testing.T) {
	started := make(chan struct{})
	kdeps := fakeKdeps(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_ = http.NewResponseController(w).Flush()
		close(started)
		<-r.Context().Done()
	})
	ctx, cancel := context.WithCancel(context.Background())
	events := make(chan engine.Event, 4)
	go kdeps.Ask(ctx, "s", "hello", nil, events)
	<-started
	cancel()
	if ev := <-events; ev.Name != "error" || ev.Text != "Stopped." {
		t.Errorf("got %+v", ev)
	}
}

func TestRecentFolders(t *testing.T) {
	home := t.TempDir()
	rememberFolder(home, "/a")
	rememberFolder(home, "/b")
	rememberFolder(home, "/a")
	if got := strings.Join(recentFolders(home), ","); got != "/a,/b" {
		t.Errorf("got %s", got)
	}
}

// fakeAsker stands in for the approvals of kdeps.
type fakeAsker struct {
	asks    chan engine.Approval
	answers chan string
}

func (f *fakeAsker) Approvals() (<-chan engine.Approval, func()) { return f.asks, func() {} }
func (f *fakeAsker) Question(context.Context, string) string     { return "Run write_file path=new.txt?" }
func (f *fakeAsker) Answer(_ context.Context, id string, allow bool) error {
	f.answers <- fmt.Sprintf("%s=%v", id, allow)
	return nil
}

func TestChatAsksBeforeAToolCall(t *testing.T) {
	asker := &fakeAsker{asks: make(chan engine.Approval, 1), answers: make(chan string, 1)}
	asker.asks <- engine.Approval{ID: "apt-1", Tool: "write_file"}
	answered := make(chan string, 1)
	kdeps := fakeKdeps(t, func(w http.ResponseWriter, _ *http.Request) {
		// kdeps answers only after the user allowed or refused the call.
		answer := <-asker.answers
		answered <- answer
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "event: done\ndata: {\"success\":true,\"data\":{\"message\":{\"content\":\"Done.\"}}}\n\n")
	})
	app, page := testApp(t, kdeps)
	app.asker = asker

	if status, _ := call(t, "POST", page.URL+"/api/approve", "secret", `{"id":"apt-1","allow":true}`); status != http.StatusNotFound {
		t.Errorf("an answer before the question: want 404, got %d", status)
	}
	go func() {
		for range 200 {
			app.mu.Lock()
			_, waits := app.waiting["apt-1"]
			app.mu.Unlock()
			if waits {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if status, body := call(t, "POST", page.URL+"/api/approve", "secret", `{"id":"apt-1","allow":true}`); status != http.StatusOK {
			t.Errorf("approve: %d %s", status, body)
		}
	}()
	_, body := call(t, "POST", page.URL+"/api/chat", "secret", `{"message":"write it"}`)
	want := "event: approval\ndata: {\"id\":\"apt-1\",\"question\":\"Run write_file path=new.txt?\",\"tool\":\"write_file\"}\n\n"
	if !strings.HasPrefix(body, want) || !strings.Contains(body, "event: done") {
		t.Errorf("stream:\n%s", body)
	}
	if got := <-answered; got != "apt-1=true" {
		t.Errorf("kdeps got %q", got)
	}
	// One answer for one question.
	if status, _ := call(t, "POST", page.URL+"/api/approve", "secret", `{"id":"apt-1","allow":true}`); status != http.StatusNotFound {
		t.Errorf("a second answer: want 404, got %d", status)
	}
	if status, _ := call(t, "POST", page.URL+"/api/approve", "", `{"id":"apt-1","allow":true}`); status == http.StatusOK {
		t.Error("an answer without the token passed")
	}
}
