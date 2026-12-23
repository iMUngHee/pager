// Package approval says what a person signs when they answer a session's
// question, and whether a signature over it is theirs.
//
// Another session on the machine runs as the same user and can write anything
// into the store, so nothing stored proves who answered. The signature does: its
// private half is behind the person's authentication, and the public half is in a
// file only an administrator can change.
package approval

import (
	"bufio"
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/iMUngHee/pager/internal/display"
)

// Decision is what the person answered.
type Decision string

// The decisions a statement can carry.
const (
	Approve Decision = "approve"
	Decline Decision = "decline"
)

// ParseDecision reads a decision written outside this program.
func ParseDecision(s string) (Decision, error) {
	switch d := Decision(s); d {
	case Approve, Decline:
		return d, nil
	}
	return "", fmt.Errorf("decision must be %s or %s, not %q", Approve, Decline, s)
}

// Statement is what one signature covers: this decision and this text, as the
// answer to this question.
type Statement struct {
	Store    string // the store that wrote the question
	ID       int64  // the question's id there
	Question string // its whole body
	Decision Decision
	Answer   string // the whole body of the answer
	SignedAt int64  // Unix milliseconds
}

// domain keeps a signature made for anything else from counting here.
const domain = "pager approval v1"

// Bytes is the signed message. Its layout is a contract with every program that
// signs; testdata/vector.json holds an example.
func (s Statement) Bytes() []byte {
	var b []byte
	text := func(t string) {
		b = binary.BigEndian.AppendUint64(b, uint64(len(t)))
		b = append(b, t...)
	}
	question := sha256.Sum256([]byte(s.Question))
	text(domain)
	text(s.Store)
	b = binary.BigEndian.AppendUint64(b, uint64(s.ID))
	b = append(b, question[:]...)
	text(string(s.Decision))
	text(s.Answer)
	return binary.BigEndian.AppendUint64(b, uint64(s.SignedAt))
}

// CheckText refuses a question or an answer that could not be compared by
// reading it. Shown line by line, texts that differ only in the kind of their
// line breaks look the same, so there may be only one kind.
func CheckText(s string) error {
	if !utf8.ValidString(s) {
		return errors.New("the text is not valid UTF-8")
	}
	if !display.PlainBreaks(s) {
		return errors.New(`the text has line breaks other than \n`)
	}
	return nil
}

// maxSignature is above the 72 bytes a P-256 signature in DER can take.
const maxSignature = 80

// ParseSignature reads a signature as programs hand it over: DER in base64.
func ParseSignature(s string) ([]byte, error) {
	sig, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return nil, fmt.Errorf("signature is not base64: %w", err)
	}
	if len(sig) == 0 || len(sig) > maxSignature {
		return nil, fmt.Errorf("signature has %d bytes, not 1 to %d", len(sig), maxSignature)
	}
	return sig, nil
}

// Key is one public key whose signatures count.
type Key struct {
	Name  string
	point []byte // uncompressed
	pub   *ecdsa.PublicKey
}

// Fingerprint is a short form of the key for a person to compare.
func (k Key) Fingerprint() string {
	sum := sha256.Sum256(k.point)
	return "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])
}

// Keys are the keys of one key file.
type Keys []Key

// Verify reports whether one of the keys signed s.
func (ks Keys) Verify(s Statement, sig []byte) bool {
	sum := sha256.Sum256(s.Bytes())
	for _, k := range ks {
		if ecdsa.VerifyASN1(k.pub, sum[:], sig) {
			return true
		}
	}
	return false
}

// Source finds the keys to judge with. System is the only one outside tests.
type Source func() (Keys, error)

// Once is src, asked at most once, so that everything one operation shows or
// stores is judged with the same keys. A nil src has none.
func Once(src Source) Source {
	return sync.OnceValues(func() (Keys, error) {
		if src == nil {
			return nil, errors.New("no key file was given")
		}
		return src()
	})
}

// ParseKeys reads a key file: a name and the base64 of the uncompressed P-256
// point on each line, and comments after '#'. One bad line refuses the whole
// file, so a mistake is noticed instead of a key silently missing.
func ParseKeys(data []byte) (Keys, error) {
	var keys Keys
	lines := bufio.NewScanner(bytes.NewReader(data))
	for n := 1; lines.Scan(); n++ {
		line, _, _ := strings.Cut(lines.Text(), "#")
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if len(fields) != 2 {
			return nil, fmt.Errorf("line %d: want a name and a key", n)
		}
		for _, k := range keys {
			if k.Name == fields[0] {
				return nil, fmt.Errorf("line %d: the name %q is used twice", n, fields[0])
			}
		}
		point, err := base64.StdEncoding.DecodeString(fields[1])
		if err != nil {
			return nil, fmt.Errorf("line %d: the key is not base64", n)
		}
		pub, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), point)
		if err != nil {
			return nil, fmt.Errorf("line %d: not an uncompressed P-256 public key", n)
		}
		keys = append(keys, Key{Name: fields[0], point: point, pub: pub})
	}
	if err := lines.Err(); err != nil {
		return nil, err
	}
	if len(keys) == 0 {
		return nil, errors.New("it holds no key")
	}
	return keys, nil
}
