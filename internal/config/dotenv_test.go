package config

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestParseDotEnv(t *testing.T) {
	src := "\ufeff# comment\n" +
		"\n" +
		"PLAIN=value\n" +
		"SPACED = spaced value   \n" +
		"DOLLAR=Pa$SW0RD x\n" +
		"REF=${PLAIN}\n" +
		`DQ="a \"q\" \\ \n end"` + "\n" +
		`SQ='single $X \' \\'` + "\n" +
		"export EXPORTED=yes\n" +
		"INLINE=abc # comment\n" +
		"HASH=abc#def\n" +
		"EMPTY=\n" +
		"EMPTY_COMMENT= # only a comment\n" +
		`QUOTED_COMMENT="quoted" # comment` + "\n" +
		"WIN=crlf\r\n" +
		"DUP=1\n" +
		"DUP=2\n" +
		"NOVALUE\n" +
		`BAD="unterminated` + "\n" +
		`GARBAGE="x" y` + "\n" +
		"=nokey\n" +
		"LAST=last"

	values, invalid := ParseDotEnv(src)

	want := map[string]string{
		"PLAIN":          "value",
		"SPACED":         "spaced value",
		"DOLLAR":         "Pa$SW0RD x",
		"REF":            "${PLAIN}",
		"DQ":             "a \"q\" \\ \n end",
		"SQ":             `single $X ' \`,
		"EXPORTED":       "yes",
		"INLINE":         "abc",
		"HASH":           "abc#def",
		"EMPTY":          "",
		"EMPTY_COMMENT":  "",
		"QUOTED_COMMENT": "quoted",
		"WIN":            "crlf",
		"DUP":            "2",
		"LAST":           "last",
	}
	for _, k := range slices.Sorted(maps.Keys(want)) {
		if values[k] != want[k] {
			t.Errorf("%s = %q, want %q", k, values[k], want[k])
		}
	}
	if len(values) != len(want) {
		t.Errorf("values = %q", values)
	}
	if want := []int{18, 19, 20, 21}; !slices.Equal(invalid, want) {
		t.Errorf("invalid lines = %v, want %v", invalid, want)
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
