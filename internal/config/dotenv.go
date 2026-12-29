package config

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Python's \s also matches Unicode whitespace, Go's only ASCII: these classes
// are Python's \s, and \s without line breaks.
const (
	pySpace = `\t-\r\x1c-\x1f\x85\p{Z}`
	pyBlank = `\t\v\f\x1c-\x1f\x85\p{Z}`
)

// The .env parser follows python-dotenv, which the Python exporter used, so the
// same file gives the same values: only ${NAME} and ${NAME:-default} are
// expanded, a $ on its own stays, e.g. in a password.
var (
	dotenvMultilineWhitespace = regexp.MustCompile(`^[` + pySpace + `]*`)
	dotenvWhitespace          = regexp.MustCompile(`^[` + pyBlank + `]*`)
	dotenvExport              = regexp.MustCompile(`^(?:export[` + pyBlank + `]+)?`)
	dotenvSingleQuotedKey     = regexp.MustCompile(`^'([^']+)'`)
	dotenvUnquotedKey         = regexp.MustCompile(`^([^=#` + pySpace + `]+)`)
	dotenvEqualSign           = regexp.MustCompile(`^(=[` + pyBlank + `]*)`)
	dotenvSingleQuotedValue   = regexp.MustCompile(`(?s)^'((?:\\.|[^'\\])*)'`)
	dotenvDoubleQuotedValue   = regexp.MustCompile(`(?s)^"((?:\\.|[^"\\])*)"`)
	dotenvUnquotedValue       = regexp.MustCompile(`^([^\r\n]*)`)
	dotenvInlineComment       = regexp.MustCompile(`[` + pySpace + `]+#.*`)
	dotenvComment             = regexp.MustCompile(`^(?:[` + pyBlank + `]*#[^\r\n]*)?`)
	dotenvEndOfLine           = regexp.MustCompile(`^[` + pyBlank + `]*(?:\r\n|\n|\r|$)`)
	dotenvTrailingSpace       = regexp.MustCompile(`[` + pySpace + `]+$`)
	dotenvRestOfLine          = regexp.MustCompile(`^[^\r\n]*(?:\r\n|\n|\r)?`)
	dotenvDoubleQuoteEscapes  = regexp.MustCompile(`\\[\\'"abfnrtv]`)
	dotenvSingleQuoteEscapes  = regexp.MustCompile(`\\[\\']`)
)

var dotenvEscapes = map[string]string{
	`\\`: `\`, `\'`: `'`, `\"`: `"`, `\a`: "\a", `\b`: "\b",
	`\f`: "\f", `\n`: "\n", `\r`: "\r", `\t`: "\t", `\v`: "\v",
}

var errNoMatch = errors.New("no match")

type dotenvReader struct {
	s    string
	pos  int
	line int
}

func (r *dotenvReader) peek() string {
	if r.pos >= len(r.s) {
		return ""
	}
	return r.s[r.pos : r.pos+1]
}

func (r *dotenvReader) read(re *regexp.Regexp) ([]string, error) {
	m := re.FindStringSubmatch(r.s[r.pos:])
	if m == nil {
		return nil, errNoMatch
	}
	r.pos += len(m[0])
	// \r\n is one newline
	r.line += strings.Count(m[0], "\n") + strings.Count(m[0], "\r") - strings.Count(m[0], "\r\n")
	return m, nil
}

// binding reads one statement. key is empty for blank and comment lines, hasValue
// is false for a key without =.
func (r *dotenvReader) binding() (key, value string, hasValue bool, err error) {
	if _, err = r.read(dotenvMultilineWhitespace); err != nil || r.pos >= len(r.s) {
		return "", "", false, err
	}
	if _, err = r.read(dotenvExport); err != nil {
		return "", "", false, err
	}
	switch r.peek() {
	case "#":
	case "'":
		m, err := r.read(dotenvSingleQuotedKey)
		if err != nil {
			return "", "", false, err
		}
		key = m[1]
	default:
		m, err := r.read(dotenvUnquotedKey)
		if err != nil {
			return "", "", false, err
		}
		key = m[1]
	}
	if _, err = r.read(dotenvWhitespace); err != nil {
		return "", "", false, err
	}
	if r.peek() == "=" {
		m, err := r.read(dotenvEqualSign)
		if err != nil {
			return "", "", false, err
		}
		hasValue = true
		// KEY= # comment is empty, KEY=#value isn't
		if len(m[1]) == 1 || r.peek() != "#" {
			if value, err = r.value(); err != nil {
				return "", "", false, err
			}
		}
	}
	if _, err = r.read(dotenvComment); err != nil {
		return "", "", false, err
	}
	if _, err = r.read(dotenvEndOfLine); err != nil {
		return "", "", false, err
	}
	return key, value, hasValue, nil
}

func (r *dotenvReader) value() (string, error) {
	switch r.peek() {
	case "'":
		m, err := r.read(dotenvSingleQuotedValue)
		if err != nil {
			return "", err
		}
		return decodeEscapes(dotenvSingleQuoteEscapes, m[1]), nil
	case `"`:
		m, err := r.read(dotenvDoubleQuotedValue)
		if err != nil {
			return "", err
		}
		return decodeEscapes(dotenvDoubleQuoteEscapes, m[1]), nil
	case "", "\n", "\r":
		return "", nil
	}
	m, err := r.read(dotenvUnquotedValue)
	if err != nil {
		return "", err
	}
	value := m[1]
	if strings.Contains(value, "#") {
		value = dotenvInlineComment.ReplaceAllString(value, "")
	}
	return dotenvTrailingSpace.ReplaceAllString(value, ""), nil
}

func decodeEscapes(re *regexp.Regexp, s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	return re.ReplaceAllStringFunc(s, func(escape string) string { return dotenvEscapes[escape] })
}

// ParseDotEnv parses the content of a .env file like python-dotenv. lookup resolves
// ${NAME} before the values defined earlier in the file. It returns the values and
// the lines of statements it couldn't parse and skipped.
func ParseDotEnv(content string, lookup func(string) (string, bool)) (map[string]string, []int) {
	r := &dotenvReader{s: strings.TrimPrefix(content, "\ufeff"), line: 1}
	values := map[string]string{}
	// keys without =: set without a value, they resolve to empty and aren't exported
	valueless := map[string]bool{}
	var invalid []int
	for r.pos < len(r.s) {
		startLine := r.line
		key, value, hasValue, err := r.binding()
		if err != nil {
			invalid = append(invalid, startLine)
			// skip the rest of the line where parsing failed, as python-dotenv does
			_, _ = r.read(dotenvRestOfLine)
			continue
		}
		if key == "" {
			continue
		}
		if !hasValue {
			delete(values, key)
			valueless[key] = true
			continue
		}
		// resolved before the key counts as set: ${KEY} sees its earlier binding
		values[key] = expandVariables(value, func(name string) (string, bool) {
			if v, ok := lookup(name); ok {
				return v, true
			}
			if valueless[name] {
				return "", true
			}
			v, ok := values[name]
			return v, ok
		})
		delete(valueless, key)
	}
	return values, invalid
}

// expandVariables replaces ${NAME} and ${NAME:-default}.
func expandVariables(value string, lookup func(string) (string, bool)) string {
	var b strings.Builder
	cursor, searchFrom := 0, 0
	for {
		start := strings.Index(value[searchFrom:], "${")
		if start == -1 {
			break
		}
		start += searchFrom
		nameEnd := strings.IndexAny(value[start+2:], "}:")
		if nameEnd == -1 {
			break
		}
		end := start + 2 + nameEnd
		name := value[start+2 : end]
		def := ""
		if value[end] == ':' {
			if !strings.HasPrefix(value[end:], ":-") {
				searchFrom = end
				continue
			}
			defEnd := strings.Index(value[end+2:], "}")
			if defEnd == -1 {
				break
			}
			def = value[end+2 : end+2+defEnd]
			end = end + 2 + defEnd
		}
		b.WriteString(value[cursor:start])
		if v, ok := lookup(name); ok {
			b.WriteString(v)
		} else {
			b.WriteString(def)
		}
		cursor, searchFrom = end+1, end+1
	}
	b.WriteString(value[cursor:])
	return b.String()
}

// LoadDotEnv loads the first .env file found in the working directory or one of
// its parents. Variables already set in the environment win. It returns the
// file's path, empty without one, and the lines it skipped.
func LoadDotEnv() (path string, invalidLines []int, err error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", nil, err
	}
	for {
		path = filepath.Join(dir, ".env")
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", nil, nil
		}
		dir = parent
	}

	content, err := os.ReadFile(path)
	if err != nil {
		return path, nil, err
	}
	values, invalidLines := ParseDotEnv(string(content), os.LookupEnv)
	for key, value := range values {
		if _, set := os.LookupEnv(key); set {
			continue
		}
		if err := os.Setenv(key, value); err != nil {
			return path, invalidLines, err
		}
	}
	return path, invalidLines, nil
}
