package repl

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMarkdownWithoutColorIsPlainText(t *testing.T) {
	in := "# Title\n\nUse `go test` and **be careful** with a*b.\n\n- one\n- two\n\n```go\nx := a * b // `raw`\n```\n> note\n"
	want := "Title\n\nUse go test and be careful with a*b.\n\n• one\n• two\n\n  go\n  x := a * b // `raw`\n│ note\n"
	if got := (Style{}).Markdown(in); got != want {
		t.Errorf("got:\n%q\nwant:\n%q", got, want)
	}
}

func TestMarkdownWithColor(t *testing.T) {
	got := Style{Color: true}.Markdown("Run `make` **now**")
	if got != "Run "+yellow+"make"+reset+" "+bold+"now"+reset+"\n" {
		t.Errorf("got %q", got)
	}
}

func TestMarkdownRemovesControlCharacters(t *testing.T) {
	got := Style{Color: true}.Markdown("safe\x1b]0;title\x07 text\x1b[2J")
	if strings.ContainsAny(got, "\x1b\x07") {
		t.Errorf("an answer must not send escape codes: %q", got)
	}
}

func TestExpandRefs(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one\ntwo\n"), 0o600)
	os.WriteFile(filepath.Join(dir, "bin.dat"), []byte{0, 1, 2}, 0o600)

	os.WriteFile(filepath.Join(dir, "shot.PNG"), []byte{0x89, 'P', 'N', 'G'}, 0o600)
	got, files, notes := expandRefs("see @shot.PNG.", dir, pasteStore{})
	if got != "see shot.PNG." || len(files) != 1 || files[0] != filepath.Join(dir, "shot.PNG") || !strings.Contains(notes[0], "attached") {
		t.Errorf("a picture is attached, not put in the text: %q %q %q", got, files, notes)
	}

	got, files, notes = expandRefs("explain @a.txt, and mail joel@example.com about @missing and @bin.dat", dir, pasteStore{})
	if len(files) != 0 {
		t.Errorf("no file to attach here: %q", files)
	}
	want := "explain \n--- @a.txt ---\none\ntwo\n--- end of @a.txt ---\n, and mail joel@example.com about @missing and @bin.dat"
	if got != want {
		t.Errorf("got:\n%q\nwant:\n%q", got, want)
	}
	if len(notes) != 2 || !strings.Contains(notes[0], "2 lines") || !strings.Contains(notes[1], "not a text file") {
		t.Errorf("notes: %q", notes)
	}
}
