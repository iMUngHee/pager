package approval_test

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/iMUngHee/pager/internal/approval"
	"github.com/iMUngHee/pager/internal/approval/approvaltest"
)

// vector is testdata/vector.json, the example programs that sign compare with.
type vector struct {
	OriginStore string `json:"origin_store"`
	OriginID    int64  `json:"origin_id"`
	Question    string `json:"question"`
	Decision    string `json:"decision"`
	Answer      string `json:"answer"`
	SignedAt    int64  `json:"signed_at"`
	Bytes       string `json:"signed_bytes_hex"`
	PublicKey   string `json:"public_key_base64"`
	Fingerprint string `json:"fingerprint"`
	Signature   string `json:"signature_base64"`
}

// TestVector: a changed byte here means every signature made outside this
// repository stops counting.
func TestVector(t *testing.T) {
	raw, err := os.ReadFile("testdata/vector.json")
	if err != nil {
		t.Fatal(err)
	}
	var v vector
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	decision, err := approval.ParseDecision(v.Decision)
	if err != nil {
		t.Fatal(err)
	}
	s := approval.Statement{Store: v.OriginStore, ID: v.OriginID, Question: v.Question, Decision: decision, Answer: v.Answer, SignedAt: v.SignedAt}
	if got := hex.EncodeToString(s.Bytes()); got != v.Bytes {
		t.Errorf("signed bytes = %s, want %s", got, v.Bytes)
	}
	keys, err := approval.ParseKeys([]byte("# comment\n\nexample " + v.PublicKey + " # mine\n"))
	if err != nil {
		t.Fatal(err)
	}
	if keys[0].Name != "example" || keys[0].Fingerprint() != v.Fingerprint {
		t.Errorf("key = %s %s, want example %s", keys[0].Name, keys[0].Fingerprint(), v.Fingerprint)
	}
	sig, err := approval.ParseSignature(v.Signature)
	if err != nil {
		t.Fatal(err)
	}
	if !keys.Verify(s, sig) {
		t.Error("the example's signature does not verify")
	}
}

// TestApprovalCoversEveryPart changes one part of a signed statement at a time.
func TestApprovalCoversEveryPart(t *testing.T) {
	person, other := approvaltest.New(t), approvaltest.New(t)
	keys, err := person.Source()
	if err != nil {
		t.Fatal(err)
	}
	signed := approval.Statement{Store: "s1", ID: 12, Question: "deploy?", Decision: approval.Decline, Answer: "yes", SignedAt: 1000}
	sig := person.Sign(signed)
	if !keys.Verify(signed, sig) {
		t.Fatal("the statement as signed does not verify")
	}
	for name, change := range map[string]func(*approval.Statement){
		"store":    func(s *approval.Statement) { s.Store = "s2" },
		"id":       func(s *approval.Statement) { s.ID++ },
		"question": func(s *approval.Statement) { s.Question += "\n" },
		"decision": func(s *approval.Statement) { s.Decision = approval.Approve },
		"answer":   func(s *approval.Statement) { s.Answer = "Yes" },
		"time":     func(s *approval.Statement) { s.SignedAt++ },
	} {
		s := signed
		change(&s)
		if keys.Verify(s, sig) {
			t.Errorf("a statement with another %s verifies", name)
		}
	}
	if keys.Verify(signed, other.Sign(signed)) {
		t.Error("another person's signature verifies")
	}
	both, err := approval.ParseKeys([]byte(person.Line() + strings.Replace(other.Line(), "person", "other", 1)))
	if err != nil {
		t.Fatal(err)
	}
	if !both.Verify(signed, other.Sign(signed)) {
		t.Error("the second key of a file does not count")
	}
	if approval.Keys(nil).Verify(signed, sig) {
		t.Error("a signature verifies with no key")
	}
}

func TestParseKeysRefusesAFileWithAMistake(t *testing.T) {
	good := approvaltest.New(t).Line()
	for name, file := range map[string]string{
		"nothing":    "# nothing\n",
		"no name":    strings.Fields(good)[1] + "\n",
		"three":      strings.TrimSpace(good) + " more\n",
		"not base64": good + "b !!!\n",
		"not a key":  good + "b aGVsbG8=\n",
		"same name":  good + good,
	} {
		if keys, err := approval.ParseKeys([]byte(file)); err == nil || keys != nil {
			t.Errorf("%s: %d keys, %v; want a refusal", name, len(keys), err)
		}
	}
}

func TestParseKeysNamesTheLine(t *testing.T) {
	_, err := approval.ParseKeys([]byte("# mine\n\n" + approvaltest.New(t).Line() + "x\n"))
	if err == nil || !strings.HasPrefix(err.Error(), "line 4: ") {
		t.Errorf("a mistake on line 4: %v", err)
	}
}

func TestParseSignatureAndDecision(t *testing.T) {
	sized := func(n int) string { return base64.StdEncoding.EncodeToString(make([]byte, n)) }
	if _, err := approval.ParseSignature(sized(80)); err != nil {
		t.Errorf("80 bytes: %v", err)
	}
	for _, bad := range []string{"", "!!!", "aGVsbG8", sized(81)} {
		if _, err := approval.ParseSignature(bad); err == nil {
			t.Errorf("signature %q was accepted", bad)
		}
	}
	if _, err := approval.ParseSignature("MAYCAQECAQE="); err != nil {
		t.Errorf("a short DER value: %v", err)
	}
	for _, bad := range []string{"", "Approve", "approved"} {
		if _, err := approval.ParseDecision(bad); err == nil {
			t.Errorf("decision %q was accepted", bad)
		}
	}
}

func TestCheckText(t *testing.T) {
	for _, good := range []string{"", "one\ntwo\n", "tab\tand 👨‍👩‍👧"} {
		if err := approval.CheckText(good); err != nil {
			t.Errorf("%q: %v", good, err)
		}
	}
	for _, bad := range []string{"a\r\nb", "a\rb", "a\vb", "a\fb", "a\u0085b", "a\u2028b", "a\u2029b", "a\xffb"} {
		if approval.CheckText(bad) == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}
