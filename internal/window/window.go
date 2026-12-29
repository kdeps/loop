// Package window is the window client of loop: a page that loop serves on
// this computer and opens in a window of its own. The page talks to loop,
// and loop talks to kdeps.
package window

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/kdeps/loop/internal/agent"
	"github.com/kdeps/loop/internal/config"
	"github.com/kdeps/loop/internal/engine"
)

//go:embed ui/*
var ui embed.FS

// Options are the settings of one window.
type Options struct {
	Home   string
	Dir    string // the first workspace
	Config config.Config
	// FindKdeps gives the path of the kdeps program. The window calls it on
	// each start of kdeps, so that it works after the user installs kdeps.
	FindKdeps func() (string, error)
	Version   string // version of loop
	Port      int    // port of the page; 0 picks a free one
	// Open opens the address in a window. nil opens nothing.
	Open func(url string) error
	// Stay keeps loop running after the window closes.
	Stay bool
	// Log gets one line for each thing the user may want to know.
	Log io.Writer
}

// App is a running window client.
type App struct {
	opts  Options
	token string
	quit  chan struct{}
	once  sync.Once

	mu      sync.Mutex
	ws      *agent.Workspace
	server  *engine.Server
	startup error // why kdeps did not start for ws
	ready   bool
	busy    bool // a request is running

	viewers  int // open pages
	lastSeen time.Time
	seen     bool
}

// Run serves the window until the user closes it, ctx ends, or Quit.
func Run(ctx context.Context, opts Options) error {
	if opts.Log == nil {
		opts.Log = io.Discard
	}
	secret := make([]byte, 24)
	if _, err := rand.Read(secret); err != nil {
		return err
	}
	app := &App{opts: opts, token: hex.EncodeToString(secret), quit: make(chan struct{})}
	if err := app.open(opts.Dir); err != nil {
		return err
	}
	defer app.stopServer()

	listener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", opts.Port))
	if err != nil {
		return fmt.Errorf("open the port of the window: %w", err)
	}
	address := fmt.Sprintf("http://127.0.0.1:%d/", listener.Addr().(*net.TCPAddr).Port)
	srv := &http.Server{Handler: app.Handler(), ReadHeaderTimeout: 10 * time.Second}
	served := make(chan error, 1)
	go func() { served <- srv.Serve(listener) }()

	// The secret is after the #, so it reaches the page and no log or server.
	url := address + "#t=" + app.token
	fmt.Fprintf(opts.Log, "loop window: %s\n", url)
	if opts.Open != nil {
		if err := opts.Open(url); err != nil {
			fmt.Fprintf(opts.Log, "The window did not open (%v). Open the address above in a browser.\n", err)
		}
	}
	if !opts.Stay {
		go app.leaveWithLastViewer()
	}

	select {
	case <-ctx.Done():
	case <-app.quit:
	case err := <-served:
		return err
	}
	shutdown, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_ = srv.Shutdown(shutdown)
	return nil
}

// Quit ends Run.
func (a *App) Quit() { a.once.Do(func() { close(a.quit) }) }

// leaveWithLastViewer ends loop when the last page has been closed for a few
// seconds. A reload opens the page again in less time than that.
func (a *App) leaveWithLastViewer() {
	const grace = 6 * time.Second
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-a.quit:
			return
		case <-tick.C:
		}
		a.mu.Lock()
		gone := a.seen && a.viewers == 0 && time.Since(a.lastSeen) > grace && !a.busy
		a.mu.Unlock()
		if gone {
			a.Quit()
			return
		}
	}
}

// open makes dir the workspace and starts kdeps for it in the background.
func (a *App) open(dir string) error {
	ws, err := agent.Open(a.opts.Home, dir)
	if err != nil {
		return err
	}
	a.mu.Lock()
	if a.busy {
		a.mu.Unlock()
		return errors.New("the agent is working: stop it first")
	}
	old := a.server
	a.ws, a.server, a.ready, a.startup = ws, nil, false, nil
	a.mu.Unlock()
	if old != nil {
		old.Stop()
	}
	rememberFolder(a.opts.Home, ws.Dir)
	go a.start(ws)
	return nil
}

// start starts kdeps for ws and records when it answers, or why it did not.
func (a *App) start(ws *agent.Workspace) {
	fail := func(err error) {
		a.mu.Lock()
		if a.ws == ws {
			a.startup = err
		}
		a.mu.Unlock()
	}
	kdeps, err := a.opts.FindKdeps()
	if err != nil {
		fail(err)
		return
	}
	port, err := engine.FreePort()
	if err != nil {
		fail(err)
		return
	}
	workflow, err := ws.Write(agent.Window, agent.Options{Config: a.opts.Config, Port: port})
	if err != nil {
		fail(err)
		return
	}
	server, err := engine.Start(kdeps, workflow, ws, a.opts.Config, port)
	if err != nil {
		fail(err)
		return
	}
	a.mu.Lock()
	if a.ws != ws { // the user chose another folder in the meantime
		a.mu.Unlock()
		server.Stop()
		return
	}
	a.server = server
	a.mu.Unlock()

	err = server.Ready(context.Background())
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.server != server {
		return
	}
	if err != nil {
		a.startup = err
		return
	}
	a.ready = true
}

func (a *App) stopServer() {
	a.mu.Lock()
	server := a.server
	a.server = nil
	a.mu.Unlock()
	if server != nil {
		server.Stop()
	}
}

// Handler is the page and its API.
func (a *App) Handler() http.Handler {
	files, _ := fs.Sub(ui, "ui")
	static := http.FileServer(http.FS(files))
	mux := http.NewServeMux()
	mux.Handle("GET /", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy",
			"default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; img-src 'self' data:")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		static.ServeHTTP(w, r)
	}))
	mux.HandleFunc("GET /api/state", a.guard(a.handleState))
	mux.HandleFunc("GET /api/history", a.guard(a.handleHistory))
	mux.HandleFunc("GET /api/alive", a.guard(a.handleAlive))
	mux.HandleFunc("POST /api/chat", a.guard(a.handleChat))
	mux.HandleFunc("POST /api/new", a.guard(a.handleNew))
	mux.HandleFunc("POST /api/workspace", a.guard(a.handleWorkspace))
	mux.HandleFunc("POST /api/browse", a.guard(a.handleBrowse))
	mux.HandleFunc("POST /api/quit", a.guard(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		a.Quit()
	}))
	return a.localOnly(mux)
}

// localOnly refuses a request that names another host. A web page that
// points its own name at 127.0.0.1 gets no answer this way.
func (a *App) localOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil {
			host = r.Host
		}
		if host != "127.0.0.1" && host != "localhost" {
			http.Error(w, "loop answers only on this computer", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// guard lets only the page of this run call the API: the agent runs
// commands, so no other page or program of this computer may ask it to.
func (a *App) guard(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		got := r.Header.Get("X-Loop-Token")
		if got == "" && r.Method == http.MethodGet {
			got = r.URL.Query().Get("t") // EventSource cannot send a header
		}
		if subtle.ConstantTimeCompare([]byte(got), []byte(a.token)) != 1 {
			writeError(w, http.StatusUnauthorized, "This page is from an earlier run of loop. Start loop window again.")
			return
		}
		next(w, r)
	}
}

type stateView struct {
	Workspace string   `json:"workspace"`
	Session   string   `json:"session"`
	Model     string   `json:"model"`
	Backend   string   `json:"backend,omitempty"`
	Mode      string   `json:"mode"`
	Version   string   `json:"version"`
	Engine    string   `json:"engine"` // starting, ready or failed
	Detail    string   `json:"detail,omitempty"`
	Busy      bool     `json:"busy"`
	Recent    []string `json:"recent"`
	CanBrowse bool     `json:"canBrowse"`
}

func (a *App) handleState(w http.ResponseWriter, _ *http.Request) {
	a.mu.Lock()
	view := stateView{
		Workspace: a.ws.Dir, Session: a.ws.Session,
		Model: a.opts.Config.Model, Backend: a.opts.Config.Backend, Mode: a.opts.Config.Mode,
		Version: a.opts.Version, Engine: "starting", Busy: a.busy,
		CanBrowse: runtime.GOOS == "windows",
	}
	switch {
	case a.startup != nil:
		view.Engine, view.Detail = "failed", a.startup.Error()
	case a.ready && a.server != nil && a.server.Ended():
		view.Engine, view.Detail = "failed", "kdeps stopped. Choose the folder again to start it."
	case a.ready:
		view.Engine = "ready"
	case a.server != nil:
		view.Detail = a.server.LastLine()
	}
	a.mu.Unlock()
	view.Recent = recentFolders(a.opts.Home)
	writeJSON(w, http.StatusOK, view)
}

func (a *App) handleHistory(w http.ResponseWriter, _ *http.Request) {
	a.mu.Lock()
	ws := a.ws
	a.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"session": ws.Session, "turns": readTranscript(ws)})
}

// handleAlive is open for as long as a page is. loop counts the pages to
// know when the user has closed the window.
func (a *App) handleAlive(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	flush(w)
	a.mu.Lock()
	a.viewers++
	a.seen = true
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.viewers--
		a.lastSeen = time.Now()
		a.mu.Unlock()
	}()
	tick := time.NewTicker(15 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-a.quit:
			return
		case <-tick.C:
			_, _ = io.WriteString(w, ": alive\n\n")
			flush(w)
		}
	}
}

func (a *App) handleNew(w http.ResponseWriter, _ *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.busy {
		writeError(w, http.StatusConflict, "The agent is working. Stop it first.")
		return
	}
	if err := a.ws.NewSession(); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"session": a.ws.Session})
}

func (a *App) handleWorkspace(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Dir string `json:"dir"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	dir := strings.TrimSpace(body.Dir)
	if dir == "" {
		writeError(w, http.StatusBadRequest, "Name a folder.")
		return
	}
	if !filepath.IsAbs(dir) {
		writeError(w, http.StatusBadRequest, "Give the full path of the folder.")
		return
	}
	if err := a.open(dir); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (a *App) handleBrowse(w http.ResponseWriter, r *http.Request) {
	dir, err := browseFolder(r.Context())
	if err != nil {
		writeError(w, http.StatusNotImplemented, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"dir": dir})
}

// handleChat runs one request of the user and streams the answer as
// server-sent events: text, restart, tool, then done or error.
func (a *App) handleChat(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Message string `json:"message"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	message := strings.TrimSpace(body.Message)
	if message == "" {
		writeError(w, http.StatusBadRequest, "The message is empty.")
		return
	}
	a.mu.Lock()
	switch {
	case a.busy:
		a.mu.Unlock()
		writeError(w, http.StatusConflict, "The agent is working on the last message.")
		return
	case a.startup != nil:
		err := a.startup
		a.mu.Unlock()
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	case !a.ready || a.server == nil || a.server.Ended():
		a.mu.Unlock()
		writeError(w, http.StatusServiceUnavailable, "kdeps is not ready yet.")
		return
	}
	a.busy = true
	ws, server := a.ws, a.server
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.busy = false
		a.lastSeen = time.Now()
		a.mu.Unlock()
	}()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	flush(w)

	turn := Turn{Message: message}
	events := make(chan event, 16)
	// When the page leaves or stops the answer, the context ends the call to
	// kdeps, and kdeps stops the run.
	go ask(r.Context(), server, ws.Session, message, events)
	tools, unsubscribe := server.Tools()
	defer unsubscribe()

	for {
		select {
		case tool := <-tools:
			turn.Tools = append(turn.Tools, tool)
			send(w, "tool", tool)
		case ev, open := <-events:
			if !open {
				return
			}
			switch ev.name {
			case "done":
				// Tool lines can come a moment after the answer.
				for drained := false; !drained; {
					select {
					case tool := <-tools:
						turn.Tools = append(turn.Tools, tool)
						send(w, "tool", tool)
					case <-time.After(50 * time.Millisecond):
						drained = true
					}
				}
				turn.Answer = ev.text
				appendTranscript(ws, turn)
				send(w, "done", map[string]string{"text": ev.text})
				return
			case "error":
				if r.Context().Err() != nil {
					turn.Stopped = true
				} else {
					turn.Error = ev.text
				}
				appendTranscript(ws, turn)
				send(w, "error", map[string]string{"message": ev.text})
				return
			default:
				send(w, ev.name, map[string]string{"text": ev.text})
			}
		}
	}
}

// event is one step of an answer: text (a piece of it), restart (forget the
// pieces so far), done (the whole answer) or error.
type event struct{ name, text string }

// ask sends one message to kdeps and turns its answer into events. It
// closes events after done or error.
func ask(ctx context.Context, server *engine.Server, session, message string, events chan<- event) {
	defer close(events)
	fail := func(text string) { events <- event{"error", text} }

	payload, _ := json.Marshal(map[string]string{"message": message, "session": session})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL, bytes.NewReader(payload))
	if err != nil {
		fail(err.Error())
		return
	}
	req.Header.Set("Authorization", "Bearer "+server.Token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	// No timeout: a turn of the agent can take many minutes. The context ends it.
	resp, err := (&http.Client{Transport: engine.Transport()}).Do(req)
	if err != nil {
		if ctx.Err() != nil {
			fail("Stopped.")
			return
		}
		fail("kdeps did not answer: " + err.Error())
		return
	}
	defer resp.Body.Close()

	if !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		events <- answerEvent(data)
		return
	}
	reader := bufio.NewReaderSize(resp.Body, 64*1024)
	var name string
	var data strings.Builder
	for {
		line, err := reader.ReadString('\n')
		line = strings.TrimRight(line, "\r\n")
		switch {
		case strings.HasPrefix(line, "event:"):
			name = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		case strings.HasPrefix(line, "data:"):
			data.WriteString(strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
		case line == "" && name != "":
			switch name {
			case "text", "restart":
				var piece struct {
					Text string `json:"text"`
				}
				_ = json.Unmarshal([]byte(data.String()), &piece)
				events <- event{name, piece.Text}
			case "done", "error":
				events <- answerEvent([]byte(data.String()))
				return
			}
			name = ""
			data.Reset()
		}
		if err != nil {
			if ctx.Err() != nil {
				fail("Stopped.")
			} else {
				fail("kdeps ended the answer early.")
			}
			return
		}
	}
}

// answerEvent reads the JSON answer of kdeps: the reply of the chat, or the
// message of the error.
func answerEvent(data []byte) event {
	var answer struct {
		Success bool `json:"success"`
		Data    struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"data"`
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
		Meta struct {
			RequestID string `json:"requestID"`
		} `json:"meta"`
	}
	if err := json.Unmarshal(data, &answer); err != nil {
		return event{"error", "kdeps gave an answer that loop cannot read."}
	}
	if !answer.Success {
		text := answer.Error.Message
		if text == "" {
			text = "kdeps could not answer."
		}
		return event{"error", text}
	}
	return event{"done", answer.Data.Message.Content}
}

func send(w http.ResponseWriter, name string, payload any) {
	data, err := json.Marshal(payload)
	if err != nil {
		return
	}
	_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", name, data)
	flush(w)
}

func flush(w http.ResponseWriter) { _ = http.NewResponseController(w).Flush() }

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

// readJSON reads a small JSON body. It answers the request itself when the
// body is wrong, and then returns false.
func readJSON(w http.ResponseWriter, r *http.Request, into any) bool {
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		writeError(w, http.StatusUnsupportedMediaType, "Send JSON.")
		return false
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(into); err != nil {
		writeError(w, http.StatusBadRequest, "The request is not valid JSON, or is too large.")
		return false
	}
	return true
}

// Turn is one request with its answer, as the page shows it again later.
type Turn struct {
	Message string        `json:"message"`
	Answer  string        `json:"answer,omitempty"`
	Tools   []engine.Tool `json:"tools,omitempty"`
	Error   string        `json:"error,omitempty"`
	Stopped bool          `json:"stopped,omitempty"`
}

func transcriptPath(ws *agent.Workspace) string {
	return filepath.Join(ws.StateDir, "transcripts", ws.Session+".jsonl")
}

// appendTranscript keeps a turn for the page. The model reads the
// conversation that kdeps stores, not this file.
func appendTranscript(ws *agent.Workspace, turn Turn) {
	path := transcriptPath(ws)
	if os.MkdirAll(filepath.Dir(path), 0o700) != nil {
		return
	}
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer file.Close()
	if data, err := json.Marshal(turn); err == nil {
		_, _ = file.Write(append(data, '\n'))
	}
}

func readTranscript(ws *agent.Workspace) []Turn {
	turns := []Turn{}
	data, err := os.ReadFile(transcriptPath(ws))
	if err != nil {
		return turns
	}
	for _, line := range bytes.Split(data, []byte("\n")) {
		var turn Turn
		if len(line) > 0 && json.Unmarshal(line, &turn) == nil {
			turns = append(turns, turn)
		}
	}
	return turns
}

const keptFolders = 8

func recentPath(home string) string { return filepath.Join(home, "recent.json") }

// recentFolders are the folders that the window worked on, the last one first.
func recentFolders(home string) []string {
	folders := []string{}
	data, err := os.ReadFile(recentPath(home))
	if err != nil {
		return folders
	}
	_ = json.Unmarshal(data, &folders)
	return folders
}

// LastFolder is the folder that the window worked on last, or "".
func LastFolder(home string) string {
	for _, dir := range recentFolders(home) {
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			return dir
		}
	}
	return ""
}

func rememberFolder(home, dir string) {
	folders := []string{dir}
	for _, old := range recentFolders(home) {
		if old != dir && len(folders) < keptFolders {
			folders = append(folders, old)
		}
	}
	if data, err := json.Marshal(folders); err == nil {
		_ = os.MkdirAll(home, 0o700)
		_ = os.WriteFile(recentPath(home), data, 0o600)
	}
}
