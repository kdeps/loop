package repl

import (
	"regexp"
	"strings"
)

// Style writes text for a terminal, with colors or without.
type Style struct{ Color bool }

const (
	reset  = "\x1b[0m"
	bold   = "\x1b[1m"
	dim    = "\x1b[2m"
	italic = "\x1b[3m"
	red    = "\x1b[31m"
	green  = "\x1b[32m"
	yellow = "\x1b[33m"
	cyan   = "\x1b[36m"
)

func (s Style) wrap(code, text string) string {
	if !s.Color || text == "" {
		return text
	}
	return code + text + reset
}

// Dim, Bold, Red, Green and Cyan style a piece of text.
func (s Style) Dim(text string) string   { return s.wrap(dim, text) }
func (s Style) Bold(text string) string  { return s.wrap(bold, text) }
func (s Style) Red(text string) string   { return s.wrap(red, text) }
func (s Style) Green(text string) string { return s.wrap(green, text) }
func (s Style) Cyan(text string) string  { return s.wrap(cyan, text) }

var (
	inlineCode = regexp.MustCompile("`([^`\n]+)`")
	strong     = regexp.MustCompile(`\*\*([^*\n]+)\*\*`)
	emphasis   = regexp.MustCompile(`(^|[\s(])\*([^*\s][^*\n]*)\*`)
	link       = regexp.MustCompile(`\[([^\]\n]+)\]\(([^)\s]+)\)`)
	heading    = regexp.MustCompile(`^(#{1,6})\s+(.*)$`)
	bullet     = regexp.MustCompile(`^(\s*)[-*+]\s+(.*)$`)
	rule       = regexp.MustCompile(`^\s*([-*_])(\s*[-*_]){2,}\s*$`)
	control    = regexp.MustCompile("[\x00-\x08\x0b-\x1f\x7f]")
)

// Markdown gives the answer of a model as text for the terminal: headings,
// lists, bold, code and code blocks in color. Without color it takes the
// marks of bold and code away and changes nothing else. It removes control
// characters, so that an answer cannot move the cursor or change the title.
func (s Style) Markdown(text string) string {
	var out strings.Builder
	inFence := false
	for _, line := range strings.Split(strings.TrimRight(text, "\n"), "\n") {
		line = control.ReplaceAllString(strings.TrimRight(line, "\r"), "")
		trimmed := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(trimmed, "```"):
			inFence = !inFence
			if lang := strings.TrimPrefix(trimmed, "```"); inFence && lang != "" {
				out.WriteString(s.Dim("  "+lang) + "\n")
			}
			continue
		case inFence:
			out.WriteString("  " + s.wrap(yellow, line) + "\n")
			continue
		case rule.MatchString(line):
			out.WriteString(s.Dim("────────────────────") + "\n")
			continue
		}
		if m := heading.FindStringSubmatch(line); m != nil {
			out.WriteString(s.wrap(bold+cyan, s.inline(m[2], false)) + "\n")
			continue
		}
		if m := bullet.FindStringSubmatch(line); m != nil {
			out.WriteString(m[1] + s.Cyan("•") + " " + s.inline(m[2], true) + "\n")
			continue
		}
		if quote, isQuote := strings.CutPrefix(trimmed, ">"); isQuote {
			out.WriteString(s.Dim("│ ") + s.wrap(italic, s.inline(strings.TrimSpace(quote), false)) + "\n")
			continue
		}
		out.WriteString(s.inline(line, true) + "\n")
	}
	return out.String()
}

// inline styles the marks inside one line. With styles false it only takes
// the marks away, for text that has a style of its own.
func (s Style) inline(line string, styles bool) string {
	pick := func(code string) string {
		if s.Color && styles {
			return code + "$1" + reset
		}
		return "$1"
	}
	// Code first: its text keeps the * that it has.
	var codes []string
	line = inlineCode.ReplaceAllStringFunc(line, func(match string) string {
		code := match[1 : len(match)-1]
		if s.Color && styles {
			code = yellow + code + reset
		}
		codes = append(codes, code)
		return "\x00"
	})
	line = strong.ReplaceAllString(line, pick(bold))
	if s.Color && styles {
		line = emphasis.ReplaceAllString(line, "$1"+italic+"$2"+reset)
		line = link.ReplaceAllString(line, "$1 "+dim+"($2)"+reset)
	} else {
		line = emphasis.ReplaceAllString(line, "$1$2")
		line = link.ReplaceAllString(line, "$1 ($2)")
	}
	for _, code := range codes {
		line = strings.Replace(line, "\x00", code, 1)
	}
	return line
}
