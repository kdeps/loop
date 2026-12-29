package repl

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

func readPaste(t *testing.T, src io.Reader, dir string) string {
	t.Helper()
	out, err := io.ReadAll(newPasteReader(src, pasteStore{dir}.save))
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func TestPasteReader(t *testing.T) {
	dir := t.TempDir()
	// Typed keys, an arrow key and a short paste of one line pass.
	in := "ab\x1b[A" + pasteStart + "short text\n" + pasteEnd + "c\r"
	if got := readPaste(t, strings.NewReader(in), dir); got != "ab\x1b[Ashort textc\r" {
		t.Errorf("got %q", got)
	}

	// A paste of more lines is one name on the line, also when its bytes
	// come one at a time.
	in = "see " + pasteStart + "line 1\r\nline 2\rline 3" + pasteEnd + "\r"
	for _, src := range []io.Reader{strings.NewReader(in), iotest.OneByteReader(strings.NewReader(in))} {
		got := readPaste(t, src, dir)
		if !strings.HasPrefix(got, "see @paste:") || !strings.HasSuffix(got, " \r") || strings.Contains(got, "line") {
			t.Fatalf("got %q", got)
		}
		id := strings.TrimSuffix(strings.TrimPrefix(got, "see @paste:"), " \r")
		text, ok := pasteStore{dir}.load(id)
		if !ok || text != "line 1\nline 2\nline 3" {
			t.Errorf("kept %q, %v", text, ok)
		}
		expanded, _, notes := expandRefs("explain @paste:"+id+" please", t.TempDir(), pasteStore{dir})
		if !strings.Contains(expanded, "--- pasted text ---\nline 1\nline 2\nline 3\n--- end of pasted text ---") ||
			!strings.HasSuffix(expanded, " please") || len(notes) != 1 || notes[0] != "pasted text: 3 lines" {
			t.Errorf("expanded %q, notes %q", expanded, notes)
		}
	}

	// A long line is kept too.
	long := strings.Repeat("x", pasteInlineBytes+1)
	if got := readPaste(t, strings.NewReader(pasteStart+long+pasteEnd), dir); !strings.HasPrefix(got, "@paste:") {
		t.Errorf("got %q", got)
	}

	// An escape at the end of the input is not lost.
	if got := readPaste(t, strings.NewReader("a\x1b[2"), dir); got != "a\x1b[2" {
		t.Errorf("got %q", got)
	}
}

func TestPasteStore(t *testing.T) {
	// No folder to write in: the text goes on the line.
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := (pasteStore{filepath.Join(file, "pastes")}).save("a\nb"); got != "a b" {
		t.Errorf("got %q", got)
	}

	dir := t.TempDir()
	store := pasteStore{dir}
	for _, id := range []string{"", "../x", "a/b", "missing"} {
		if _, ok := store.load(id); ok {
			t.Errorf("load(%q) found a paste", id)
		}
	}
	_, _, notes := expandRefs("see @paste:gone", dir, store)
	if len(notes) != 1 || !strings.Contains(notes[0], "does not have this paste") {
		t.Errorf("notes %q", notes)
	}

	old, fresh := filepath.Join(dir, "old.txt"), filepath.Join(dir, "new.txt")
	for _, path := range []string{old, fresh} {
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	past := time.Now().Add(-pasteKeep - time.Hour)
	if err := os.Chtimes(old, past, past); err != nil {
		t.Fatal(err)
	}
	store.clean(time.Now())
	if _, err := os.Stat(old); err == nil {
		t.Error("the old paste is still there")
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Error("the new paste is gone")
	}
}
