package apps

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// FirefoxThemeLine selects the built-in system theme, which follows the
// light/dark scheme Omarchy sets.
const FirefoxThemeLine = `user_pref("extensions.activeThemeID", "default-theme@mozilla.org");`

var themePref = regexp.MustCompile(`^\s*user_pref\(\s*"extensions\.activeThemeID"`)

// setThemeLine replaces the first theme pref in place, drops duplicates, and
// appends the line when there is none.
func setThemeLine(content string) string {
	lines := strings.SplitAfter(content, "\n")
	out := make([]string, 0, len(lines)+1)
	found := false
	for _, line := range lines {
		if !themePref.MatchString(line) {
			out = append(out, line)
			continue
		}
		if !found {
			out = append(out, FirefoxThemeLine+"\n")
			found = true
		}
	}
	result := strings.Join(out, "")
	if found {
		return result
	}
	if result != "" && !strings.HasSuffix(result, "\n") {
		result += "\n"
	}
	return result + FirefoxThemeLine + "\n"
}

type iniSection struct {
	name   string
	values map[string]string
}

func parseINI(content string) []iniSection {
	sections := make([]iniSection, 0)
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			sections = append(sections, iniSection{name: line[1 : len(line)-1], values: map[string]string{}})
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if ok && len(sections) > 0 {
			sections[len(sections)-1].values[strings.TrimSpace(key)] = strings.TrimSpace(value)
		}
	}
	return sections
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// firefoxProfile returns the default profile directory, or "" when Firefox
// has not created one yet.
func firefoxProfile(home string) (string, error) {
	bases := []string{
		filepath.Join(home, ".config", "mozilla", "firefox"),
		filepath.Join(home, ".mozilla", "firefox"),
	}
	for _, base := range bases {
		data, err := os.ReadFile(filepath.Join(base, "profiles.ini"))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("read Firefox profiles: %w", err)
		}
		resolve := func(p string) string {
			if filepath.IsAbs(p) {
				return p
			}
			return filepath.Join(base, p)
		}
		sections := parseINI(string(data))
		for _, s := range sections {
			if p := s.values["Default"]; strings.HasPrefix(s.name, "Install") && p != "" && isDir(resolve(p)) {
				return resolve(p), nil
			}
		}
		for _, s := range sections {
			if p := s.values["Path"]; strings.Contains(filepath.Base(p), "default-release") && isDir(resolve(p)) {
				return resolve(p), nil
			}
		}
	}
	for _, base := range bases {
		matches, _ := filepath.Glob(filepath.Join(base, "*.default-release"))
		for _, p := range matches {
			if isDir(p) {
				return p, nil
			}
		}
	}
	return "", nil
}

type themeState struct {
	path    string // empty when there is no profile
	desired string
	pending bool
}

func inspectTheme(home string) (themeState, error) {
	profile, err := firefoxProfile(home)
	if err != nil || profile == "" {
		return themeState{}, err
	}
	path := filepath.Join(profile, "user.js")
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return themeState{}, fmt.Errorf("read Firefox user.js: %w", err)
	}
	desired := setThemeLine(string(data))
	return themeState{path: path, desired: desired, pending: desired != string(data)}, nil
}

func (t themeState) write() error {
	path, perm := t.path, os.FileMode(0o644)
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}
	if info, err := os.Stat(path); err == nil {
		perm = info.Mode().Perm()
	}
	if err := atomicWrite(path, strings.NewReader(t.desired), perm); err != nil {
		return fmt.Errorf("write Firefox user.js: %w", err)
	}
	return nil
}
