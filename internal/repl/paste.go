package repl

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// A terminal in bracketed paste mode puts these around pasted text, so that
// a program can tell a paste from typed keys.
const (
	pasteOn    = "\x1b[?2004h"
	pasteOff   = "\x1b[?2004l"
	pasteStart = "\x1b[200~"
	pasteEnd   = "\x1b[201~"
)

// A paste of one line that is not longer than this goes on the line as if
// the user typed it. A longer paste, or one of more lines, is kept in a
// file, and the line gets a short @paste:<id> in its place.
const pasteInlineBytes = 240

// pasteRef is the start of the name of a paste in a message.
const pasteRef = "paste:"

// pasteKeep is how long loop keeps the file of a paste.
const pasteKeep = 30 * 24 * time.Hour

// pasteReader reads the keys of the terminal and takes each paste out before
// the line editor sees it: the lines of a paste would else each be sent as
// a request of their own.
type pasteReader struct {
	src io.Reader
	// keep saves the text of a paste and gives what goes on the line.
	keep func(text string) string

	pending []byte // the start of what can be a marker
	out     []byte // what the line editor has not read yet
	body    []byte // the paste so far
	inPaste bool
	err     error
}

func newPasteReader(src io.Reader, keep func(string) string) *pasteReader {
	return &pasteReader{src: src, keep: keep}
}

// Close does not close the terminal: the next prompt reads from it again.
func (p *pasteReader) Close() error { return nil }

func (p *pasteReader) Read(buf []byte) (int, error) {
	for len(p.out) == 0 {
		if p.err != nil {
			return 0, p.err
		}
		chunk := make([]byte, 4096)
		n, err := p.src.Read(chunk)
		p.feed(chunk[:n])
		if err != nil {
			p.err = err
			// The end of the input in a marker: give what there is.
			p.out = append(p.out, p.pending...)
			p.pending = nil
		}
	}
	n := copy(buf, p.out)
	p.out = p.out[n:]
	return n, nil
}

func (p *pasteReader) feed(data []byte) {
	data = append(p.pending, data...)
	p.pending = nil
	for len(data) > 0 {
		marker := pasteStart
		if p.inPaste {
			marker = pasteEnd
		}
		at := bytes.IndexByte(data, 0x1b)
		if at < 0 {
			p.take(data)
			return
		}
		p.take(data[:at])
		data = data[at:]
		switch {
		case bytes.HasPrefix(data, []byte(marker)):
			data = data[len(marker):]
			if p.inPaste {
				p.finish()
			}
			p.inPaste = !p.inPaste
		case len(data) < len(marker) && strings.HasPrefix(marker, string(data)):
			// The rest of the marker comes with the next read.
			p.pending = append([]byte(nil), data...)
			return
		default:
			p.take(data[:1])
			data = data[1:]
		}
	}
}

func (p *pasteReader) take(data []byte) {
	if p.inPaste {
		p.body = append(p.body, data...)
		return
	}
	p.out = append(p.out, data...)
}

// finish puts a paste on the line: the text of a short one, the name of
// the file of another.
func (p *pasteReader) finish() {
	text := strings.ReplaceAll(string(p.body), "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	p.body = p.body[:0]
	trimmed := strings.Trim(text, "\n")
	if !strings.Contains(trimmed, "\n") && len(trimmed) <= pasteInlineBytes {
		p.out = append(p.out, trimmed...)
		return
	}
	p.out = append(p.out, p.keep(text)...)
}

// pasteStore keeps pastes as files in a folder of the workspace.
type pasteStore struct{ dir string }

// save keeps text and gives the @paste:<id> for the line. When the file
// cannot be written, the text goes on the line with spaces for its line ends.
func (s pasteStore) save(text string) string {
	id := make([]byte, 4)
	_, _ = rand.Read(id)
	name := hex.EncodeToString(id)
	err := os.MkdirAll(s.dir, 0o700)
	if err == nil {
		err = os.WriteFile(filepath.Join(s.dir, name+".txt"), []byte(text), 0o600)
	}
	if err != nil {
		return strings.Join(strings.Fields(text), " ")
	}
	return "@" + pasteRef + name + " "
}

// load gives the text of a paste.
func (s pasteStore) load(id string) (string, bool) {
	if s.dir == "" || id == "" || strings.ContainsAny(id, `/\.`) {
		return "", false
	}
	data, err := os.ReadFile(filepath.Join(s.dir, id+".txt"))
	return string(data), err == nil
}

// clean removes the pastes that are older than pasteKeep.
func (s pasteStore) clean(now time.Time) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		info, err := entry.Info()
		if err == nil && !info.IsDir() && now.Sub(info.ModTime()) > pasteKeep {
			_ = os.Remove(filepath.Join(s.dir, entry.Name()))
		}
	}
}

// pasteBlock is a paste as the agent reads it.
func pasteBlock(text string) (block, note string) {
	text = strings.Trim(text, "\n")
	lines := strings.Count(text, "\n") + 1
	return fmt.Sprintf("\n--- pasted text ---\n%s\n--- end of pasted text ---\n", text),
		fmt.Sprintf("pasted text: %d lines", lines)
}
