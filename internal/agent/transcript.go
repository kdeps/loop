package agent

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// ToolCall is one finished tool call of the agent.
type ToolCall struct {
	Name string `json:"name"`
	// Millis is how long the call took.
	Millis int `json:"millis"`
}

// Turn is one request with its answer, as loop shows it again later. The
// model reads the conversation that kdeps stores, not this record.
type Turn struct {
	Message string     `json:"message"`
	Answer  string     `json:"answer,omitempty"`
	Tools   []ToolCall `json:"tools,omitempty"`
	Error   string     `json:"error,omitempty"`
	Stopped bool       `json:"stopped,omitempty"`
}

func (w *Workspace) transcriptPath(session string) string {
	return filepath.Join(w.StateDir, "transcripts", session+".jsonl")
}

// AppendTurn keeps a turn of the current conversation.
func (w *Workspace) AppendTurn(turn Turn) {
	path := w.transcriptPath(w.Session)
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

// Turns are the kept turns of a conversation, the oldest first.
func (w *Workspace) Turns(session string) []Turn {
	turns := []Turn{}
	data, err := os.ReadFile(w.transcriptPath(session))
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

// SessionInfo describes one kept conversation of a workspace.
type SessionInfo struct {
	ID      string
	Updated time.Time
	Turns   int
	// First is the first request of the conversation.
	First string
}

// Sessions are the conversations of this workspace that have a turn, the
// last used first.
func (w *Workspace) Sessions() []SessionInfo {
	entries, err := os.ReadDir(filepath.Join(w.StateDir, "transcripts"))
	if err != nil {
		return nil
	}
	var sessions []SessionInfo
	for _, entry := range entries {
		id, isTranscript := strings.CutSuffix(entry.Name(), ".jsonl")
		info, err := entry.Info()
		if !isTranscript || err != nil {
			continue
		}
		turns := w.Turns(id)
		if len(turns) == 0 {
			continue
		}
		sessions = append(sessions, SessionInfo{ID: id, Updated: info.ModTime(), Turns: len(turns), First: turns[0].Message})
	}
	sort.Slice(sessions, func(i, j int) bool { return sessions[i].Updated.After(sessions[j].Updated) })
	return sessions
}

// UseSession makes an earlier conversation the current one. id can be the
// start of a name when only one conversation starts with it.
func (w *Workspace) UseSession(id string) (bool, error) {
	var match string
	for _, session := range w.Sessions() {
		if session.ID == id {
			match = id
			break
		}
		if strings.HasPrefix(session.ID, id) {
			if match != "" {
				return false, nil
			}
			match = session.ID
		}
	}
	if match == "" {
		return false, nil
	}
	w.Session = match
	return true, w.saveState()
}
