// Package approvaltest signs statements for the tests of other packages.
package approvaltest

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"testing"

	"github.com/iMUngHee/pager/internal/approval"
)

// Person holds a fresh private key.
type Person struct {
	t    testing.TB
	priv *ecdsa.PrivateKey
}

// New makes a person nobody else can sign for.
func New(t testing.TB) Person {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return Person{t, priv}
}

// Sign signs s.
func (p Person) Sign(s approval.Statement) []byte {
	p.t.Helper()
	sum := sha256.Sum256(s.Bytes())
	sig, err := ecdsa.SignASN1(rand.Reader, p.priv, sum[:])
	if err != nil {
		p.t.Fatal(err)
	}
	return sig
}

// Line is the person's line in a key file.
func (p Person) Line() string {
	p.t.Helper()
	point, err := p.priv.PublicKey.Bytes()
	if err != nil {
		p.t.Fatal(err)
	}
	return "person " + base64.StdEncoding.EncodeToString(point) + "\n"
}

// Source finds this person's key, as if it were in the key file.
func (p Person) Source() (approval.Keys, error) { return approval.ParseKeys([]byte(p.Line())) }
