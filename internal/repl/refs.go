package repl

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"
)

// maxRefBytes is the size of the largest file that @file puts in a request.
const maxRefBytes = 256 * 1024

// maxAttachBytes is the size of the largest picture or document that @file attaches.
const maxAttachBytes = 20 << 20

// attachable are the kinds of file that kdeps gives to a model as a picture,
// or as the text that it reads from the document.
var attachable = map[string]bool{
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true, ".bmp": true,
	".pdf": true, ".docx": true, ".xlsx": true, ".pptx": true, ".odt": true, ".ods": true, ".odp": true,
}

var fileRef = regexp.MustCompile(`(^|\s)@([^\s@]+)`)

// expandRefs puts the text of each @file of a message in its place, under a
// line with the name. A path is relative to dir. A name that is no readable
// text file stays as it is, so that @someone in a sentence is not an error.
// A picture or a document (PDF, Word, Excel, PowerPoint) is not put in the
// text: its path is in files, and kdeps gives it to the model. notes says
// what was put in, attached and left out.
//
// @paste:<id> is a paste that loop kept in pastes: its text goes in its place.
func expandRefs(message, dir string, pastes pasteStore) (expanded string, files, notes []string) {
	expanded = fileRef.ReplaceAllStringFunc(message, func(match string) string {
		lead := ""
		if !strings.HasPrefix(match, "@") {
			lead, match = match[:1], match[1:]
		}
		name := strings.TrimRight(strings.TrimPrefix(match, "@"), ".,;:!?)")
		tail := strings.TrimPrefix(match, "@"+name)
		if id, ok := strings.CutPrefix(name, pasteRef); ok {
			text, found := pastes.load(id)
			if !found {
				notes = append(notes, fmt.Sprintf("@%s: loop does not have this paste any more", name))
				return lead + match
			}
			block, note := pasteBlock(text)
			notes = append(notes, note)
			return lead + block + tail
		}
		path := name
		if strings.HasPrefix(path, "~/") {
			if home, err := os.UserHomeDir(); err == nil {
				path = filepath.Join(home, path[2:])
			}
		}
		if !filepath.IsAbs(path) {
			path = filepath.Join(dir, path)
		}
		info, err := os.Stat(path)
		if err != nil || info.IsDir() {
			return lead + match
		}
		if attachable[strings.ToLower(filepath.Ext(path))] {
			if info.Size() > maxAttachBytes {
				notes = append(notes, fmt.Sprintf("@%s is larger than %d MB: loop left it out", name, maxAttachBytes>>20))
				return lead + match
			}
			files = append(files, path)
			notes = append(notes, fmt.Sprintf("@%s: attached", name))
			return lead + name + tail
		}
		if info.Size() > maxRefBytes {
			notes = append(notes, fmt.Sprintf("@%s is larger than %d KB: the agent can read it with its tools", name, maxRefBytes/1024))
			return lead + match
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return lead + match
		}
		if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
			notes = append(notes, fmt.Sprintf("@%s is not a text file: loop left it out", name))
			return lead + match
		}
		notes = append(notes, fmt.Sprintf("@%s: %d lines", name, strings.Count(strings.TrimRight(string(data), "\n"), "\n")+1))
		return fmt.Sprintf("%s\n--- @%s ---\n%s\n--- end of @%s ---\n%s", lead, name, strings.TrimRight(string(data), "\n"), name, tail)
	})
	return expanded, files, notes
}
