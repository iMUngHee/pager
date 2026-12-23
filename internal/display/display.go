// Package display makes text another session wrote safe to print beside text
// pager writes itself.
//
// Everything here runs when text is shown, on whatever is stored, so a value
// saved before a rule existed is covered too.
package display

import (
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// MaxLabelRunes caps how much of a sender label is ever shown.
const MaxLabelRunes = 64

// Label is a sender label as it may be displayed: one line, every
// control or line-separating character escaped, at most MaxLabelRunes runes.
//
// It runs at display time on whatever is stored, so labels written before this
// existed are covered too. The point is structural rather than cosmetic: the
// lines around a sender header — the quoted body, the provenance line under a
// relayed message — are written by pager itself, and a label that could break
// the line could forge them.
func Label(label string) string {
	return Clip(label, MaxLabelRunes)
}

// Clip folds s to one line of at most limit runes, escaping what could end or
// reshape a line. A negative limit keeps all of it. Invalid UTF-8 is replaced rather than passed through.
func Clip(s string, limit int) string {
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "\uFFFD")
	}
	var b strings.Builder
	n := 0
	for _, r := range s {
		if n == limit {
			b.WriteString("…")
			break
		}
		switch {
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == '\t':
			b.WriteString(`\t`)
		case ReshapesLine(r):
			fmt.Fprintf(&b, `\u%04x`, r)
		default:
			b.WriteRune(r)
		}
		n++
	}
	return b.String()
}

// ReshapesLine reports whether r could end a line or change how the rest of it
// reads: control characters, the Unicode line separators, and format characters
// such as bidirectional overrides.
func ReshapesLine(r rune) bool {
	return unicode.IsControl(r) || r == '\u2028' || r == '\u2029' || unicode.In(r, unicode.Cf)
}

// lineBreaks maps everything a reader might take for the end of a line onto
// "\n": CRLF and a bare CR (which returns a terminal's cursor to the start of
// the row), the Unicode line and paragraph separators, NEL, vertical tab and
// form feed.
var lineBreaks = strings.NewReplacer(
	"\r\n", "\n", "\r", "\n", "\u2028", "\n", "\u2029", "\n", "\u0085", "\n", "\v", "\n", "\f", "\n")

// BodyLines splits a body into the lines a reader could see. Splitting on
// "\n" alone would let a body that uses any other line break start a line
// that is not marked as body — one that could pass for pager's own.
func BodyLines(body string) []string {
	return strings.Split(lineBreaks.Replace(body), "\n")
}

// PlainBreaks reports whether "\n" is the only line break in s, so that
// BodyLines loses nothing of it.
func PlainBreaks(s string) bool { return lineBreaks.Replace(s) == s }

// Line escapes every control and line-reshaping character in one line of
// text, with no length cap. It is for a terminal: there, an escape sequence or
// a backspace can move the cursor and paint a row pager did not write, which a
// split on line breaks alone does not stop.
func Line(s string) string {
	return Clip(s, -1)
}

// Ago renders how long before now a Unix-millisecond time was, coarsely.
func Ago(now, then int64) string {
	d := time.Duration(now-then) * time.Millisecond
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	default:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	}
}

// Count is n with its noun, pluralised with an "s".
func Count(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}
