package engine

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kdeps/loop/internal/agent"
	"github.com/kdeps/loop/internal/config"
)

// Server is a kdeps that serves the agent of one workspace as an HTTP API on
// this computer.
type Server struct {
	// URL is the address of the chat route.
	URL string
	// Token is what a caller sends as its bearer token. Only loop has it.
	Token string

	base string
	bin  string // the kdeps program, to answer an approval
	// compacts says that the workflow of this kdeps has loop.compact.
	compacts bool
	cmd      *exec.Cmd
	done     chan struct{} // closed when kdeps has ended

	mu    sync.Mutex
	lines []string // the last lines that kdeps printed
	total int      // how many lines kdeps has printed
	// noModel says that kdeps found no model for "auto": it answers with
	// PyBot, its rule-based chatbot, which cannot call tools.
	noModel bool
	// modelProblem is why kdeps could not start the model of the settings.
	modelProblem string
	subs         map[chan Tool]struct{}
	asks         map[chan Approval]struct{}
}

// Approval is a tool call that waits until a person allows it.
type Approval struct {
	// ID names the call for Answer, such as apt-1.
	ID string
	// Tool is the tool that the agent wants to call.
	Tool string
}

// Tool is one finished tool call of the agent.
type Tool = agent.ToolCall

const keptLines = 30

// FreePort gives a port on this computer that nothing listens on.
func FreePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

// Start starts kdeps on a workflow of the Window variant that listens on
// port. It returns at once: Ready waits until kdeps answers.
func Start(bin, workflow string, ws *agent.Workspace, cfg config.Config, port int) (*Server, error) {
	secret := make([]byte, 24)
	if _, err := rand.Read(secret); err != nil {
		return nil, err
	}
	base := "http://127.0.0.1:" + strconv.Itoa(port)
	s := &Server{
		URL: base + "/api/v1/chat", Token: hex.EncodeToString(secret),
		base: base, bin: bin, done: make(chan struct{}), subs: map[chan Tool]struct{}{},
	}
	// The command has no context: Stop ends it, with the processes it started.
	cmd := exec.Command(bin, "run", workflow)
	cmd.Dir = ws.Dir
	cmd.Env = Env(ws, cfg, "KDEPS_API_AUTH_TOKEN="+s.Token)
	hideWindow(cmd)
	ownGroup(cmd)
	cmd.WaitDelay = 2 * time.Second // do not wait for a grandchild that keeps the output open
	out, in := io.Pipe()
	cmd.Stdout, cmd.Stderr = in, in
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start kdeps: %w", err)
	}
	s.cmd = cmd
	running.Lock()
	running.servers[s] = struct{}{}
	running.Unlock()
	go s.read(out)
	go func() {
		_ = cmd.Wait()
		in.Close()
		close(s.done)
	}()
	return s, nil
}

// lacksCompact matches what a kdeps from before loop.compact says about a
// workflow that has it: "chat.loop: Additional property compact is not allowed".
var lacksCompact = regexp.MustCompile(`(?i)\bcompact\b[^\n]*not allowed|unknown[^\n]*\bcompact\b`)

// LacksCompact says that kdeps did not start because it does not know
// loop.compact. err is what Ready returned.
func LacksCompact(err error) bool {
	return err != nil && lacksCompact.MatchString(err.Error())
}

// SetCompact records that the workflow of this kdeps has loop.compact.
func (s *Server) SetCompact(on bool) { s.compacts = on }

// CanCompact says that Compact works with this kdeps.
func (s *Server) CanCompact() bool { return s.compacts }

// toolLine matches the fields that kdeps logs under "Tool call completed".
var toolLine = regexp.MustCompile(`\btool: "([^"]+)"\s+duration_ms: (\d+)`)

// approvalLine matches the fields that kdeps logs under "Waiting for approval".
var approvalLine = regexp.MustCompile(`\bapproval: "([^"]+)".*\bapprove: "kdeps approve ([^"\s]+)"`)

// read keeps the last lines of kdeps and tells the subscribers about each
// finished tool call.
func (s *Server) read(out io.Reader) {
	scanner := bufio.NewScanner(out)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := strings.TrimRight(scanner.Text(), "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		s.mu.Lock()
		s.lines = append(s.lines, line)
		s.total++
		if strings.Contains(line, "did not start: model auto:") || strings.Contains(line, "runs on pybot") {
			s.noModel = true
		} else if m := notStarted.FindStringSubmatch(line); m != nil && s.modelProblem == "" {
			s.modelProblem = m[1]
		}
		if len(s.lines) > keptLines {
			s.lines = s.lines[len(s.lines)-keptLines:]
		}
		if m := toolLine.FindStringSubmatch(line); m != nil {
			millis, _ := strconv.Atoi(m[2])
			for sub := range s.subs {
				select {
				case sub <- Tool{Name: m[1], Millis: millis}:
				default: // a reader that is behind misses a line, kdeps never waits
				}
			}
		}
		if m := approvalLine.FindStringSubmatch(line); m != nil {
			for ask := range s.asks {
				select {
				case ask <- Approval{ID: m[2], Tool: m[1]}:
				default:
				}
			}
		}
		s.mu.Unlock()
	}
	// Drain what a too long line left, so that kdeps never blocks on its output.
	_, _ = io.Copy(io.Discard, out)
}

// Tools gives the tool calls that finish from now on. Call the returned
// function when done.
func (s *Server) Tools() (<-chan Tool, func()) {
	ch := make(chan Tool, 64)
	s.mu.Lock()
	if s.subs == nil {
		s.subs = map[chan Tool]struct{}{}
	}
	s.subs[ch] = struct{}{}
	s.mu.Unlock()
	return ch, func() {
		s.mu.Lock()
		delete(s.subs, ch)
		s.mu.Unlock()
	}
}

// Approvals gives the tool calls that start to wait for a person from now
// on. Call the returned function when done.
func (s *Server) Approvals() (<-chan Approval, func()) {
	ch := make(chan Approval, 8)
	s.mu.Lock()
	if s.asks == nil {
		s.asks = map[chan Approval]struct{}{}
	}
	s.asks[ch] = struct{}{}
	s.mu.Unlock()
	return ch, func() {
		s.mu.Lock()
		delete(s.asks, ch)
		s.mu.Unlock()
	}
}

// Question is what kdeps asks about a waiting call, such as
// "Run write_file path=new.txt?". It is "" when kdeps does not say.
func (s *Server) Question(ctx context.Context, id string) string {
	out, err := Output(ctx, s.bin, "approve")
	if err != nil {
		return ""
	}
	return question(out, id)
}

// question finds the line of id in the list of kdeps approve:
// "  apt-1  write_file: Run write_file path=new.txt?  (6s ago, /folder)".
func question(list, id string) string {
	for _, line := range strings.Split(list, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 || (fields[0] != id && !strings.HasSuffix(fields[0], "/"+id)) {
			continue
		}
		text := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), fields[0]))
		if cut := strings.LastIndex(text, "  ("); cut > 0 {
			text = text[:cut]
		}
		if _, after, found := strings.Cut(text, ": "); found {
			text = after
		}
		return strings.TrimSpace(text)
	}
	return ""
}

// Answer allows or refuses a waiting call.
func (s *Server) Answer(ctx context.Context, id string, allow bool) error {
	verb := "reject"
	if allow {
		verb = "approve"
	}
	if _, err := Output(ctx, s.bin, verb, id); err != nil {
		return fmt.Errorf("kdeps %s %s: %w", verb, id, err)
	}
	return nil
}

// notStarted matches what kdeps prints when it cannot start a model.
var notStarted = regexp.MustCompile(`^\s*- \S+ did not start: (.+)$`)

// ModelProblem is why kdeps could not start the model that the settings
// name, such as a failed download. Empty when the model started, or when
// kdeps starts it with the first request.
func (s *Server) ModelProblem() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.modelProblem
}

// NoModel says that kdeps found no model to run: the settings name none
// ("auto"), and kdeps has no key of a provider and no model of its own to
// choose. kdeps then answers with PyBot, a rule-based chatbot that cannot
// read or change files.
func (s *Server) NoModel() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.noModel
}

// LastLine is the last thing that kdeps printed, such as the progress of a
// model download.
func (s *Server) LastLine() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.lines) == 0 {
		return ""
	}
	return strings.TrimSpace(s.lines[len(s.lines)-1])
}

// Output is the last lines that kdeps printed.
func (s *Server) Output() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Join(s.lines, "\n")
}

// Ended says that kdeps is not running any more.
func (s *Server) Ended() bool {
	select {
	case <-s.done:
		return true
	default:
		return false
	}
}

// Ready waits until kdeps answers on its port. The first start can take
// long, because kdeps downloads the model then. It fails when kdeps ends
// first, with what kdeps said.
func (s *Server) Ready(ctx context.Context) error {
	client := &http.Client{Timeout: 2 * time.Second, Transport: Transport()}
	tick := time.NewTicker(150 * time.Millisecond)
	defer tick.Stop()
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.base+"/health", nil)
		if err != nil {
			return err
		}
		if resp, err := client.Do(req); err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-s.done:
			return errors.New("kdeps stopped:\n" + string(lastErrors([]byte(s.Output()))))
		case <-tick.C:
		}
	}
}

// Stop ends kdeps and the processes that it started.
func (s *Server) Stop() {
	running.Lock()
	delete(running.servers, s)
	running.Unlock()
	terminate(s.cmd)
	select {
	case <-s.done:
	case <-time.After(3 * time.Second):
		kill(s.cmd)
		<-s.done
	}
}

// running are the started servers that nothing stopped yet.
var running = struct {
	sync.Mutex
	servers map[*Server]struct{}
}{servers: map[*Server]struct{}{}}

// StopAll stops every kdeps that loop started. loop calls it when a signal
// ends it, so that no kdeps stays behind.
func StopAll() {
	running.Lock()
	var servers []*Server
	for s := range running.servers {
		servers = append(servers, s)
	}
	running.Unlock()
	for _, s := range servers {
		s.Stop()
	}
}

// Transport is an HTTP transport for calls to kdeps on this computer. It
// uses no proxy, also when the environment names one.
func Transport() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.Proxy = nil
	return t
}
