package apps

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestSetThemeLine(t *testing.T) {
	other := `user_pref("a.b", true);` + "\n"
	old := `user_pref("extensions.activeThemeID", "firefox-compact-dark@mozilla.org");` + "\n"
	line := FirefoxThemeLine + "\n"
	for name, tc := range map[string]struct{ in, want string }{
		"empty":               {"", line},
		"append":              {other, other + line},
		"append without EOL":  {strings.TrimSuffix(other, "\n"), other + line},
		"replace in place":    {old + other, line + other},
		"collapse duplicates": {old + other + old, line + other},
		"already set":         {other + line, other + line},
	} {
		t.Run(name, func(t *testing.T) {
			got := setThemeLine(tc.in)
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
			if again := setThemeLine(got); again != got {
				t.Fatalf("not idempotent: %q", again)
			}
		})
	}
}

func TestFirefoxProfileSelection(t *testing.T) {
	const base = ".config/mozilla/firefox"
	for name, tc := range map[string]struct {
		ini  string
		dirs []string
		want string
	}{
		"install default":  {"[Profile0]\nPath=b.default-release\n[Install1]\nDefault=a.custom\n", []string{"a.custom", "b.default-release"}, "a.custom"},
		"profile path":     {"[Install1]\nDefault=gone\n[Profile0]\nPath=x.default\n[Profile1]\nPath=b.default-release\n", []string{"x.default", "b.default-release"}, "b.default-release"},
		"glob without ini": {"", []string{"b.default-release"}, "b.default-release"},
		"none":             {"", nil, ""},
	} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			for _, dir := range tc.dirs {
				writeFile(t, filepath.Join(home, base, dir, "prefs.js"), "", 0o644)
			}
			if tc.ini != "" {
				writeFile(t, filepath.Join(home, base, "profiles.ini"), tc.ini, 0o644)
			}
			got, err := firefoxProfile(home)
			if err != nil {
				t.Fatal(err)
			}
			want := ""
			if tc.want != "" {
				want = filepath.Join(home, base, tc.want)
			}
			if got != want {
				t.Fatalf("got %q, want %q", got, want)
			}
		})
	}
}

func TestApplyFirefoxTheme(t *testing.T) {
	f := newFixture(t)
	if p := f.plan(); has(p.Changes, "firefox_theme", "") || !strings.Contains(p.Summary, "theme skipped") {
		t.Fatalf("plan without a profile = %+v", p)
	}
	f.mustApply()

	userJS := filepath.Join(f.home, ".config/mozilla/firefox/a.default-release/user.js")
	writeFile(t, userJS, `user_pref("extensions.activeThemeID", "x");`+"\n", 0o600)
	if p := f.plan(); len(p.Changes) != 1 || !has(p.Changes, "firefox_theme", "user.js") {
		t.Fatalf("plan = %+v", p.Changes)
	}
	f.mustApply()
	if got := readFile(t, userJS); got != FirefoxThemeLine+"\n" {
		t.Fatalf("user.js = %q", got)
	}
	if res := f.mustApply(); res.Status != "satisfied" {
		t.Fatalf("second run = %+v", res)
	}
}
