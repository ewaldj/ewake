package core

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// Every text in the core and the UI needs a German version in lang.js.
func TestTranslations(t *testing.T) {
	read := func(p string) string {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	keys := func(s string) map[string]bool {
		m := map[string]bool{}
		for _, x := range regexp.MustCompile(`(?m)^  '((?:[^'\\]|\\.)*)': '`).FindAllStringSubmatch(s, -1) {
			m[x[1]] = true
		}
		return m
	}
	uiText, coreText, _ := strings.Cut(read("../frontend/lang.js"), "const CORE_DE")
	ui, core := keys(uiText), keys(coreText)

	n := 0
	for _, x := range regexp.MustCompile(`\bT\('((?:[^'\\]|\\.)*)'`).FindAllStringSubmatch(read("../frontend/app.js")+read("../cmd/ewake-server/web/web.js")+read("../cmd/ewake-server/web/login.js"), -1) {
		if n++; !ui[x[1]] {
			t.Errorf("UI: %q is missing", x[1])
		}
	}
	if n < 100 {
		t.Errorf("only %d texts found in app.js", n)
	}

	same := map[string]bool{"%1 ms": true, "Online · ": true, "WinRM: ": true, "SSH: %1": true, "WinRM: %1": true, "%1: %2": true, "key read only": true, "secrets.json: %1": true, "secret.key: %1": true, "secret.key: %1 bytes instead of 32": true, " (not sent to %1)": true}
	calls := regexp.MustCompile(`(?:errors\.New|Errorf|Sprintf)\(("(?:[^"\\]|\\.)*")|Status\{[^,]+, "\w+", ("(?:[^"\\]|\\.)*")|(?:p\.State, p\.Text = "\w+", |j\.err = |e\.Error = )("(?:[^"\\]|\\.)*")`)
	verb := regexp.MustCompile(`%[a-z]`)
	files, _ := filepath.Glob("*.go")
	files = append(files, "../cmd/ewake-server/auth.go", "../cmd/ewake-server/certfile.go")
	n = 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		for _, x := range calls.FindAllStringSubmatch(read(f), -1) {
			s, err := strconv.Unquote(x[1] + x[2] + x[3])
			if err != nil {
				t.Fatal(err)
			}
			i := 0
			s = verb.ReplaceAllStringFunc(s, func(string) string { i++; return fmt.Sprintf("%%%d", i) })
			if n++; !core[s] && !same[s] {
				t.Errorf("%s: %q is missing", f, s)
			}
		}
	}
	if n < 60 {
		t.Errorf("only %d messages found in core", n)
	}
}

func TestLanguage(t *testing.T) {
	p := filepath.Join(t.TempDir(), "hosts.json")
	os.WriteFile(p, []byte(`{"version":2,"settings":{"broadcasts":["10.0.0.255"],"wakeTimeout":180,"checkInterval":5}}`), 0o600)
	s, err := NewService(p)
	if err != nil {
		t.Fatal(err)
	}
	n := s.GetState().Settings
	if n.Language != "en" {
		t.Fatalf("default is %q", n.Language)
	}
	n.Language = "xx"
	if s.SaveSettings(n) == nil {
		t.Fatal("unknown language allowed")
	}
	if n.SearchFilter || n.NoColumnFilters {
		t.Fatal("default is not the filter per column")
	}
	n.Language, n.SearchFilter, n.NoColumnFilters = "de", true, true
	if err := s.SaveSettings(n); err != nil {
		t.Fatal(err)
	}
	if s, _ = NewService(p); s.GetState().Settings.Language != "de" {
		t.Fatal("language not saved")
	} else if n = s.GetState().Settings; !n.SearchFilter || !n.NoColumnFilters {
		t.Fatal("filter not saved")
	}
}
