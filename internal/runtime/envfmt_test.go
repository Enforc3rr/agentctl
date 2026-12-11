package runtime

import (
	"strings"
	"testing"
)

func TestDotenvLine(t *testing.T) {
	cases := map[string]string{
		"plain":           "K=plain",
		"a\nINJECT=1":     `K="a\nINJECT=1"`,
		`q"uote`:          `K="q\"uote"`,
		" pad":            `K=" pad"`,
		"https://x/y?a=b": "K=https://x/y?a=b",
	}
	for in, want := range cases {
		got := DotenvLine("K", in)
		if got != want {
			t.Errorf("DotenvLine(%q) = %s, want %s", in, got, want)
		}
		if strings.Contains(got, "\n") {
			t.Errorf("newline leaked for %q", in)
		}
	}
}

func TestValidEnvKey(t *testing.T) {
	for _, k := range []string{"A", "_A1", "aws_x"} {
		if !ValidEnvKey(k) {
			t.Errorf("%q rejected", k)
		}
	}
	for _, k := range []string{"", "1A", "A-B", "A\nB", "A=B"} {
		if ValidEnvKey(k) {
			t.Errorf("%q accepted", k)
		}
	}
}
