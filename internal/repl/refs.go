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

var fileRef = regexp.MustCompile(`(^|\s)@([^\s@]+)`)

// expandRefs puts the text of each @file of a message in its place, under a
// line with the name. A path is relative to dir. A name that is no readable
// text file stays as it is, so that @someone in a sentence is not an error.
// notes says what was put in and what was left out.
func expandRefs(message, dir string) (expanded string, notes []string) {
	expanded = fileRef.ReplaceAllStringFunc(message, func(match string) string {
		lead := ""
		if !strings.HasPrefix(match, "@") {
			lead, match = match[:1], match[1:]
		}
		name := strings.TrimRight(strings.TrimPrefix(match, "@"), ".,;:!?)")
		tail := strings.TrimPrefix(match, "@"+name)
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
	return expanded, notes
}
