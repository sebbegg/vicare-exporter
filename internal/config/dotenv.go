package config

import (
	"os"
	"path/filepath"
	"strings"
)

var (
	doubleQuoteEscapes = strings.NewReplacer(`\\`, `\`, `\"`, `"`, `\n`, "\n", `\r`, "\r", `\t`, "\t")
	singleQuoteEscapes = strings.NewReplacer(`\\`, `\`, `\'`, `'`)
)

// ParseDotEnv parses the content of a .env file: KEY=value lines with an optional
// export prefix, # comments, and values in single or double quotes. ${NAME}
// isn't expanded, so a $ in a password stays. It returns the values and the
// numbers of the lines it couldn't parse.
func ParseDotEnv(content string) (map[string]string, []int) {
	values := map[string]string{}
	var invalid []int
	for i, line := range strings.Split(strings.TrimPrefix(content, "\ufeff"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := parseDotEnvLine(line)
		if !ok {
			invalid = append(invalid, i+1)
			continue
		}
		values[key] = value
	}
	return values, invalid
}

func parseDotEnvLine(line string) (key, value string, ok bool) {
	key, value, found := strings.Cut(strings.TrimPrefix(line, "export "), "=")
	key = strings.TrimSpace(key)
	if !found || key == "" || strings.ContainsAny(key, " \t") {
		return "", "", false
	}
	value = strings.TrimSpace(value)
	if value == "" || (value[0] != '"' && value[0] != '\'') {
		return key, unquotedValue(value), true
	}

	quote := value[0]
	end := -1
	for i := 1; i < len(value) && end == -1; i++ {
		switch value[i] {
		case '\\':
			i++ // an escaped character, e.g. \"
		case quote:
			end = i
		}
	}
	if end == -1 {
		return "", "", false
	}
	if rest := strings.TrimSpace(value[end+1:]); rest != "" && !strings.HasPrefix(rest, "#") {
		return "", "", false
	}
	if quote == '"' {
		return key, doubleQuoteEscapes.Replace(value[1:end]), true
	}
	return key, singleQuoteEscapes.Replace(value[1:end]), true
}

// unquotedValue removes an inline comment: a # at the start or after whitespace.
func unquotedValue(value string) string {
	for i := range len(value) {
		if value[i] == '#' && (i == 0 || value[i-1] == ' ' || value[i-1] == '\t') {
			return strings.TrimSpace(value[:i])
		}
	}
	return value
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
	values, invalidLines := ParseDotEnv(string(content))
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
