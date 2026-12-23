package display

import (
	"strings"
	"testing"
	"time"
)

// TestLabel pins each thing the display-time sanitiser does, one
// case per rule, since a label is the one piece of sender text that sits
// outside the quoted body.
func TestLabel(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"sape", "sape"},
		{"홍길동 ops", "홍길동 ops"},
		{"a\nb", `a\nb`},
		{"a\rb", `a\rb`},
		{"a\tb", `a\tb`},
		{"a\u2028b", `a\u2028b`},
		{"a\u2029b", `a\u2029b`},
		{"evil\u202egnp.exe", `evil\u202egnp.exe`}, // bidi override, a format (Cf) character
		{"bell\x07", `bell\u0007`},
		{"bad\xffbyte", "bad\uFFFDbyte"},
		{strings.Repeat("x", MaxLabelRunes), strings.Repeat("x", MaxLabelRunes)},
		{strings.Repeat("x", MaxLabelRunes+1), strings.Repeat("x", MaxLabelRunes) + "…"},
	} {
		if got := Label(tc.in); got != tc.want {
			t.Errorf("Label(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestAgoRendersCoarsely(t *testing.T) {
	const now = int64(1_000_000_000)
	for _, tc := range []struct {
		name string
		age  time.Duration
		want string
	}{
		{"seconds", 30 * time.Second, "just now"},
		{"minutes", 5 * time.Minute, "5m ago"},
		{"hours", 3 * time.Hour, "3h ago"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := Ago(now, now-tc.age.Milliseconds()); got != tc.want {
				t.Errorf("Ago(%s) = %q, want %q", tc.age, got, tc.want)
			}
		})
	}
}
