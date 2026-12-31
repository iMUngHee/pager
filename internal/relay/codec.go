package relay

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"unicode/utf16"
	"unicode/utf8"
)

// The relay stream is JSON Lines that must survive whatever carries it: an ssh
// pipe, a file, a Windows console that re-encodes text between programs. So
// what pager writes is pure ASCII — every non-ASCII character escaped as
// \uXXXX — and what it reads may be anything a reasonable writer produces:
// UTF-8, byte-order marks at the start, CRLF line endings.

// MaxLine bounds one line of the stream, terminator excluded. MaxRelayBody is
// sized so that a body escaped at six bytes per byte still fits.
const MaxLine = 1 << 20

var (
	// errTruncated is input that ended inside a line. The line is incomplete
	// by definition — even if its bytes happen to parse — so it has no effect.
	errTruncated = errors.New("input ended inside a line")
	// errLineTooLong is a line past MaxLine.
	errLineTooLong = fmt.Errorf("line longer than %d bytes", MaxLine)
)

// writeLine writes v as one line of ASCII JSON.
func writeLine(w io.Writer, v any) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil { // Encode appends the '\n'
		return err
	}
	_, err := w.Write(escapeNonASCII(buf.Bytes()))
	return err
}

// escapeNonASCII rewrites every non-ASCII rune of encoding/json's output as a
// \u escape. That output is valid UTF-8 — invalid input was already replaced
// by U+FFFD — and non-ASCII bytes can only occur inside string literals, where
// a \u escape means the same thing, so the rewrite never changes the value.
func escapeNonASCII(b []byte) []byte {
	i := 0
	for i < len(b) && b[i] < utf8.RuneSelf {
		i++
	}
	if i == len(b) {
		return b
	}
	// A three-byte UTF-8 rune takes six bytes in the ASCII stream.
	out := make([]byte, i, i+2*(len(b)-i))
	copy(out, b[:i])
	for b = b[i:]; len(b) > 0; {
		if b[0] < utf8.RuneSelf {
			out = append(out, b[0])
			b = b[1:]
			continue
		}
		r, size := utf8.DecodeRune(b)
		if r > 0xffff {
			hi, lo := utf16.EncodeRune(r)
			out = appendEscape(out, hi)
			r = lo
		}
		out = appendEscape(out, r)
		b = b[size:]
	}
	return out
}

// appendEscape writes one UTF-16 code unit in JSON's six-byte notation.
func appendEscape(out []byte, r rune) []byte {
	const hex = "0123456789abcdef"
	return append(out, '\\', 'u', hex[r>>12], hex[(r>>8)&15], hex[(r>>4)&15], hex[r&15])
}

// byteOrderMark is UTF-8's. A reader skips a run of up to maxLeadingMarks of
// them at the very start of the stream: Windows PowerShell 5.1 hands the next
// stage of a pipeline two. The cap keeps a writer gone wrong from being read
// past without end; a mark beyond it is data, which the record decoder then
// refuses as malformed.
const (
	byteOrderMark   = "\xef\xbb\xbf"
	maxLeadingMarks = 4
)

// trimLeadingMarks drops up to maxLeadingMarks byte-order marks from the
// front of b.
func trimLeadingMarks(b []byte) []byte {
	for i := 0; i < maxLeadingMarks && bytes.HasPrefix(b, []byte(byteOrderMark)); i++ {
		b = b[len(byteOrderMark):]
	}
	return b
}

// lineReader yields the complete lines of a stream.
type lineReader struct {
	r       *bufio.Reader
	started bool
}

func newLineReader(r io.Reader) *lineReader {
	return &lineReader{r: bufio.NewReaderSize(r, 64<<10)}
}

// next returns the next complete line without its LF or CRLF.
//
// It returns io.EOF at a clean end, errTruncated when the stream ends inside a
// line, and errLineTooLong for a line over MaxLine. Byte-order marks are
// skipped only at the very start of the stream, up to maxLeadingMarks, and do
// not count toward the bound. A stream that is those marks and nothing else is
// a clean end, not a cut line: a writer may put them out even when it has
// nothing to write, and calling that truncated would ask for a resend of
// nothing every round. After errLineTooLong the reader is left inside that line
// and must not be read again; every caller stops the run there.
func (lr *lineReader) next() ([]byte, error) {
	limit := MaxLine + 2 // allow for the CRLF itself
	if !lr.started {
		limit += maxLeadingMarks * len(byteOrderMark) // and the leading marks
	}
	var line []byte
	for {
		chunk, err := lr.r.ReadSlice('\n')
		line = append(line, chunk...)
		if len(line) > limit {
			return nil, errLineTooLong
		}
		if err == nil {
			break
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if errors.Is(err, io.EOF) {
			if !lr.started {
				line = trimLeadingMarks(line)
			}
			if len(line) == 0 {
				return nil, io.EOF
			}
			return nil, errTruncated
		}
		return nil, err
	}

	if !lr.started {
		lr.started = true
		line = trimLeadingMarks(line)
	}
	line = bytes.TrimSuffix(line, []byte("\n"))
	line = bytes.TrimSuffix(line, []byte("\r"))
	if len(line) > MaxLine {
		return nil, errLineTooLong
	}
	return line, nil
}
