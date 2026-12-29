package config

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// The expected values are what python-dotenv, used by the Python exporter, returns.
func TestParseDotEnvLikePythonDotenv(t *testing.T) {
	src := "\ufeff# comment\n" +
		"PLAIN=value\n" +
		"SPACED = spaced value   \n" +
		"DOLLAR=Pa$SW0RD x\n" +
		`DQ="Pa$SW0RD \"quoted\" \\ \n end"` + "\n" +
		`SQ='single $X \' \\ \n'` + "\n" +
		"export EXPORTED=yes\n" +
		"INLINE=abc # comment\n" +
		"HASH=abc#def\n" +
		"EMPTY=\n" +
		"EMPTY_COMMENT= # only a comment\n" +
		"NOVALUE\n" +
		"REF=${PLAIN}-${OS_VAR}-${MISSING}-${MISSING:-def}\n" +
		"SQREF='${PLAIN}'\n" +
		"'QUOTED_KEY'=qk\n" +
		"BAD=\"unterminated\n" +
		"AFTER=after\n" +
		"GARBAGE=\"x\" y\n" +
		"MULTI=\"line1\nline2\"\n"
	env := map[string]string{"OS_VAR": "from-os"}

	values, invalid := ParseDotEnv(src, func(key string) (string, bool) {
		v, ok := env[key]
		return v, ok
	})

	want := map[string]string{
		"PLAIN":         "value",
		"SPACED":        "spaced value",
		"DOLLAR":        "Pa$SW0RD x",
		"DQ":            "Pa$SW0RD \"quoted\" \\ \n end",
		"SQ":            `single $X ' \ \n`,
		"EXPORTED":      "yes",
		"INLINE":        "abc",
		"HASH":          "abc#def",
		"EMPTY":         "",
		"EMPTY_COMMENT": "",
		"REF":           "value-from-os--def",
		"SQREF":         "value",
		"QUOTED_KEY":    "qk",
		"MULTI":         "line1\nline2",
	}
	if !maps.Equal(values, want) {
		for _, k := range slices.Sorted(maps.Keys(want)) {
			if values[k] != want[k] {
				t.Errorf("%s = %q, want %q", k, values[k], want[k])
			}
		}
		t.Errorf("values = %q", values)
	}
	if !slices.Equal(invalid, []int{16}) {
		t.Errorf("invalid lines = %v, want [16]", invalid)
	}
}

// python-dotenv counts Unicode whitespace as whitespace too, e.g. a no-break
// space before an inline comment.
func TestUnicodeWhitespaceLikePythonDotenv(t *testing.T) {
	src := "NBSP_COMMENT=secret\u00a0# comment\n" +
		"IDEO_COMMENT=secret\u3000# comment\n" +
		"NBSP_TRAIL=secret\u00a0\u2003\n" +
		"\u00a0LEAD=lead\n" +
		"NBSP_EQ=\u00a0value\n" +
		"export\u00a0EXPORTED_NBSP=yes\n" +
		"SEP_TRAIL=a\x1f\n" +
		"VT_COMMENT=a\x0b# c\n" +
		"ZWSP=a\u200b# not a space\n" +
		"KEY\u00a0SPACE=x\n"

	values, invalid := ParseDotEnv(src, func(string) (string, bool) { return "", false })

	want := map[string]string{
		"NBSP_COMMENT":  "secret",
		"IDEO_COMMENT":  "secret",
		"NBSP_TRAIL":    "secret",
		"LEAD":          "lead",
		"NBSP_EQ":       "value",
		"EXPORTED_NBSP": "yes",
		"SEP_TRAIL":     "a",
		"VT_COMMENT":    "a",
		"ZWSP":          "a\u200b# not a space",
	}
	for _, k := range slices.Sorted(maps.Keys(want)) {
		if values[k] != want[k] {
			t.Errorf("%s = %q, want %q", k, values[k], want[k])
		}
	}
	if len(values) != len(want) {
		t.Errorf("values = %q", values)
	}
	if !slices.Equal(invalid, []int{10}) {
		t.Errorf("invalid lines = %v, want [10]", invalid)
	}
}

// A key without = is set without a value: python-dotenv exports nothing for it,
// also not an earlier assignment, and ${KEY:-default} resolves to empty.
func TestKeyWithoutValueLikePythonDotenv(t *testing.T) {
	src := "OLD=old\nOLD\nBARE\nREF=${BARE:-fallback}\nSELF\nSELF=${SELF:-fallback}\nWRAP\nWRAP=x${WRAP}y\n"

	values, invalid := ParseDotEnv(src, func(string) (string, bool) { return "", false })

	if want := map[string]string{"REF": "", "SELF": "", "WRAP": "xy"}; !maps.Equal(values, want) || len(invalid) != 0 {
		t.Errorf("values = %q, invalid lines = %v, want %q and none", values, invalid, want)
	}
}

func TestLoadDotEnvFromAParentDirectoryKeepsSetVariables(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("VICARE_TEST_A=from-file\nVICARE_TEST_B=from-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Chdir(sub)
	t.Setenv("VICARE_TEST_A", "from-env")
	t.Setenv("VICARE_TEST_B", "")
	_ = os.Unsetenv("VICARE_TEST_B")

	path, _, err := LoadDotEnv()
	if err != nil {
		t.Fatal(err)
	}

	if path != filepath.Join(dir, ".env") {
		t.Errorf("path = %q", path)
	}
	if got := os.Getenv("VICARE_TEST_A"); got != "from-env" {
		t.Errorf("VICARE_TEST_A = %q, want the environment to win", got)
	}
	if got := os.Getenv("VICARE_TEST_B"); got != "from-file" {
		t.Errorf("VICARE_TEST_B = %q, want from-file", got)
	}
}
