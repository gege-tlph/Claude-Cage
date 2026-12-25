package uilocale

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"unicode"
)

func containsHan(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

func TestNativeCatalogMatchesSourceKeys(t *testing.T) {
	var catalogs map[string]map[string]string
	if err := json.Unmarshal(nativeCatalog, &catalogs); err != nil {
		t.Fatal(err)
	}
	var reference map[string]string
	for language, messages := range catalogs {
		if reference == nil {
			reference = messages
		}
		if len(messages) != len(reference) {
			t.Errorf("%s has %d native messages, want %d", language, len(messages), len(reference))
		}
		for source, text := range messages {
			if _, ok := reference[source]; !ok {
				t.Errorf("%s has an unexpected native message %q", language, source)
			}
			if strings.TrimSpace(text) == "" || strings.Count(text, "{0}") != strings.Count(source, "{0}") {
				t.Errorf("%s native message %q has a missing translation or placeholder", language, source)
			}
			if language != "zh-TW" && containsHan(text) {
				t.Errorf("%s native message %q contains untranslated Han characters: %q", language, source, text)
			}
		}
	}

	// Every text the macOS, Windows and Linux shells look up is in native.json,
	// also one of two that a condition chooses between.
	call := regexp.MustCompile(`\b(?:CageLanguage\.(?:text|format)|InterfaceLanguage\.(?:Text|Format)|ui_text|ui_format)\(`)
	literal := regexp.MustCompile(`"(?:[^"\\]|\\.)*"`)
	shellFiles := []string{
		filepath.Join("..", "..", "desktop", "windows", "MainWindow.cs"),
		filepath.Join("..", "..", "desktop", "windows", "Program.cs"),
		filepath.Join("..", "..", "desktop", "windows", "UpdateWindow.cs"),
		filepath.Join("..", "..", "desktop", "windows", "UpdateWait.cs"),
		filepath.Join("..", "..", "desktop", "windows", "UpdateProgress.cs"),
		filepath.Join("..", "..", "desktop", "windows", "InstallationRecovery.cs"),
		filepath.Join("..", "..", "desktop", "linux", "cage-desktop.c"),
	}
	mac, err := filepath.Glob(filepath.Join("..", "..", "desktop", "*.swift"))
	if err != nil || len(mac) < 10 {
		t.Fatalf("found only %d Mac shell files: %v", len(mac), err)
	}
	for _, path := range mac {
		if !strings.HasSuffix(path, "Tests.swift") {
			shellFiles = append(shellFiles, path)
		}
	}
	for _, path := range shellFiles {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		for _, at := range call.FindAllIndex(data, -1) {
			for _, quoted := range literal.FindAll(callArguments(data[at[1]:]), -1) {
				// Swift puts "\(value)" together at run time: an argument, never a key.
				if bytes.Contains(quoted, []byte(`\(`)) {
					if containsHan(string(quoted)) {
						t.Errorf("%s looks up %s, which is put together at run time", path, quoted)
					}
					continue
				}
				var key string
				if err := json.Unmarshal(quoted, &key); err != nil {
					t.Fatalf("unquote %s in %s: %v", quoted, path, err)
				}
				if _, ok := reference[key]; !ok && containsHan(key) {
					t.Errorf("%s references native key %q missing from native.json", path, key)
				}
			}
		}
	}
}

// The shells show how a start failed before there is a page: what the backend
// answers then is in native.json too, in the words of en.json.
func TestNativeCatalogHasStartFailures(t *testing.T) {
	root := filepath.Join("..", "..")
	var native map[string]map[string]string
	if err := json.Unmarshal(nativeCatalog, &native); err != nil {
		t.Fatal(err)
	}
	var page map[string]string
	readJSON(t, filepath.Join(root, "ui", "src", "locales", "en.json"), &page)
	source, err := os.ReadFile(filepath.Join(root, "internal", "workbench", "desktop.go"))
	if err != nil {
		t.Fatal(err)
	}
	answers := regexp.MustCompile(`(?:errors\.New\(|Message: )"([^"]*\p{Han}[^"]*)"`).FindAllSubmatch(source, -1)
	if len(answers) < 20 {
		t.Fatalf("found only %d answers", len(answers))
	}
	for _, answer := range answers {
		text := string(answer[1])
		if native["en"][text] == "" || native["en"][text] != page[text] {
			t.Errorf("%q reads %q in native.json and %q in en.json", text, native["en"][text], page[text])
		}
	}
}

// callArguments is source up to the parenthesis that closes the call it is in.
func callArguments(source []byte) []byte {
	depth, quoted := 1, false
	for i := 0; i < len(source); i++ {
		switch c := source[i]; {
		case quoted && c == '\\':
			i++
		case c == '"':
			quoted = !quoted
		case quoted:
		case c == '(':
			depth++
		case c == ')':
			if depth--; depth == 0 {
				return source[:i]
			}
		}
	}
	return source
}

func TestMatchHostDisplayLanguages(t *testing.T) {
	tests := []struct {
		preferred []string
		want      string
	}{
		{nil, "zh-CN"},
		{[]string{"C.UTF-8"}, "zh-CN"},
		{[]string{"en-US", "de-DE"}, "en"},
		{[]string{"en_GB.UTF-8"}, "en"},
		{[]string{"de-DE", "zh-CN"}, "zh-CN"},
		{[]string{"de-DE", "fr-CA", "ko-KR"}, "en"},
		{[]string{"zh-Hant-TW"}, "zh-CN"},
		{[]string{"zh_SG"}, "zh-CN"},
		{[]string{"ru_RU.UTF-8@saaho"}, "en"},
	}
	for _, tc := range tests {
		if got := Match(tc.preferred); got != tc.want {
			t.Errorf("Match(%q) = %q, want %q", tc.preferred, got, tc.want)
		}
	}
}
