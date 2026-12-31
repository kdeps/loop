package engine

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Event is one step of an answer: text (a piece of it), restart (forget the
// pieces so far), done (the whole answer) or error.
type Event struct{ Name, Text string }

// Ask sends one message to kdeps, with the paths of files to attach, and turns its answer into events. It
// closes events after done or error.
func (s *Server) Ask(ctx context.Context, session, message string, files []string, events chan<- Event) {
	body := map[string]any{"message": message, "session": session}
	if len(files) > 0 {
		// Paths of pictures and documents: kdeps gives them to the model.
		body["files"] = files
	}
	s.send(ctx, body, events)
}

// Compact makes the conversation shorter: kdeps replaces its older turns
// with a summary, and keeps the last ones. It gives the summary, which is
// empty when the conversation is too short. No turn runs.
func (s *Server) Compact(ctx context.Context, session string) (string, error) {
	if !s.compacts {
		return "", ErrNoCompact
	}
	events := make(chan Event, 16)
	go s.send(ctx, map[string]any{"message": "", "session": session, "compact": true}, events)
	var last Event
	for ev := range events {
		last = ev
	}
	if last.Name != "done" {
		return "", errors.New(last.Text)
	}
	return strings.TrimSpace(last.Text), nil
}

// ErrNoCompact says that the kdeps on this computer is from before
// loop.compact.
var ErrNoCompact = errors.New("this kdeps cannot make a conversation shorter")

// send posts one request to kdeps and turns its answer into events. It
// closes events after done or error.
func (s *Server) send(ctx context.Context, body map[string]any, events chan<- Event) {
	defer close(events)
	fail := func(text string) { events <- Event{"error", text} }

	payload, _ := json.Marshal(body)
	s.mu.Lock()
	before := s.total
	s.mu.Unlock()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.URL, bytes.NewReader(payload))
	if err != nil {
		fail(err.Error())
		return
	}
	req.Header.Set("Authorization", "Bearer "+s.Token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	// No timeout: a turn of the agent can take many minutes. The context ends it.
	resp, err := (&http.Client{Transport: Transport()}).Do(req)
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
		ev, id := answerEvent(data)
		events <- s.explain(before, ev, id)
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
				events <- Event{name, piece.Text}
			case "done", "error":
				ev, id := answerEvent([]byte(data.String()))
				events <- s.explain(before, ev, id)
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
func answerEvent(data []byte) (Event, string) {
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
		return Event{"error", "kdeps gave an answer that loop cannot read."}, ""
	}
	if !answer.Success {
		text := answer.Error.Message
		if text == "" {
			text = "kdeps could not answer."
		}
		return Event{"error", text}, answer.Meta.RequestID
	}
	return Event{"done", answer.Data.Message.Content}, ""
}

// errorField matches the cause that kdeps logs with a failed request.
var errorField = regexp.MustCompile(`\berror: "((?:[^"\\]|\\.)*)"`)

// explain adds the cause of a failed request to its error. The API of
// kdeps answers only "Step agent failed" or "Internal server error"; the
// cause is in what kdeps logs, on a line with the id of the request.
// A panic in kdeps has no such id: then the cause is the last error that
// kdeps logged after line before, the count of lines when the request began.
func (s *Server) explain(before int, ev Event, requestID string) Event {
	if ev.Name != "error" {
		return ev
	}
	// The log line can come a moment after the answer.
	for range 10 {
		if cause := s.cause(before, requestID); cause != "" {
			if !strings.Contains(ev.Text, cause) {
				ev.Text = strings.TrimRight(ev.Text, ".") + ": " + cause
			}
			return ev
		}
		time.Sleep(30 * time.Millisecond)
	}
	return ev
}

// cause is the last error that kdeps logged for a request, or else the
// last error that it logged after line before.
func (s *Server) cause(before int, requestID string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	// lines holds only the last lines: first is the index of line before.
	first := max(len(s.lines)-(s.total-before), 0)
	other := ""
	for i := len(s.lines) - 1; i >= 0; i-- {
		m := errorField.FindStringSubmatch(s.lines[i])
		if m == nil {
			continue
		}
		text, err := strconv.Unquote(`"` + m[1] + `"`)
		if err != nil {
			text = m[1]
		}
		text = strings.TrimPrefix(text, "resource execution failed for agent: ")
		if requestID != "" && strings.Contains(s.lines[i], `request_id: "`+requestID+`"`) {
			return text
		}
		if other == "" && i >= first && !strings.Contains(s.lines[i], "request_id: ") {
			other = text
		}
	}
	return other
}
