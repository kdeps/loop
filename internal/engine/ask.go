package engine

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
)

// Event is one step of an answer: text (a piece of it), restart (forget the
// pieces so far), done (the whole answer) or error.
type Event struct{ Name, Text string }

// Ask sends one message to kdeps, with the paths of files to attach, and turns its answer into events. It
// closes events after done or error.
func (s *Server) Ask(ctx context.Context, session, message string, files []string, events chan<- Event) {
	defer close(events)
	fail := func(text string) { events <- Event{"error", text} }

	body := map[string]any{"message": message, "session": session}
	if len(files) > 0 {
		// Paths of pictures and documents: kdeps gives them to the model.
		body["files"] = files
	}
	payload, _ := json.Marshal(body)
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
				events <- Event{name, piece.Text}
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
func answerEvent(data []byte) Event {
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
		return Event{"error", "kdeps gave an answer that loop cannot read."}
	}
	if !answer.Success {
		text := answer.Error.Message
		if text == "" {
			text = "kdeps could not answer."
		}
		return Event{"error", text}
	}
	return Event{"done", answer.Data.Message.Content}
}
