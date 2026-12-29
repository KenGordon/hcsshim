//go:build !windows

package cmd

import "testing"

// Expected values are what golang.org/x/sys/windows.EscapeArg returns.
func TestEscapeArg(t *testing.T) {
	for in, want := range map[string]string{
		``:         `""`,
		`a`:        `a`,
		`a b`:      `"a b"`,
		`a"b`:      `a\"b`,
		`a\b`:      `a\b`,
		`a\"b`:     `a\\\"b`,
		`a b\`:     `"a b\\"`,
		"a\tb":     "\"a\tb\"",
		`\\server`: `\\server`,
		`say "hi"`: `"say \"hi\""`,
		`c:\p q\\`: `"c:\p q\\\\"`,
	} {
		if got := escapeArg(in); got != want {
			t.Errorf("escapeArg(%q) = %q, want %q", in, got, want)
		}
	}
}
