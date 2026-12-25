package hostbridge

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// An edit is made to what the file holds when the user allows it, whoever
// saved it meanwhile; one that no longer fits is refused and changes nothing.
func TestEditAppliesToTheFileAsItIsWhenAllowed(t *testing.T) {
	for _, tc := range []struct {
		name, before, meanwhile string
		all                     bool
		want, refused           string
	}{
		{"line added", "title\nbody\n", "title\nbody\nadded\n", false, "TITLE\nbody\nadded\n", ""},
		{"line ends changed", "title\nbody\n", "title\r\nbody\r\n", false, "TITLE\r\nbody\r\n", ""},
		{"shorter", "title\nbody\nmore\n", "title\n", false, "TITLE\n", ""},
		{"every match", "title title\n", "a title title\n", true, "a TITLE TITLE\n", ""},
		{"text gone", "title\nbody\n", "body\n", false, "body\n", "matches 0 times instead of 1"},
		{"another match", "title\nbody\n", "title\ntitle\n", false, "title\ntitle\n", "matches 2 times instead of 1"},
		{"another match, every one asked for", "title title\n", "title title title\n", true, "title title title\n", "matches 3 times instead of 2"},
		{"now binary", "title\n", "title\x00\n", false, "title\x00\n", "binary"},
		{"now too large", "title\n", "title\n" + strings.Repeat("x", maxEditFileBytes), false, "title\n" + strings.Repeat("x", maxEditFileBytes), "edit limit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// An editor saves in place or puts a new file in its place.
			for _, replaced := range []bool{false, true} {
				file := filepath.Join(t.TempDir(), "a.txt")
				writeTestFile(t, file, tc.before)
				c := Command{AllowAnyDir: true, ApproveFile: func(context.Context, FileRequest) error {
					if !replaced {
						return os.WriteFile(file, []byte(tc.meanwhile), 0o600)
					}
					writeTestFile(t, file+".new", tc.meanwhile)
					return os.Rename(file+".new", file)
				}}
				_, err := c.editLocalFile(t.Context(), editLocalFileInput{Path: file, OldText: "title", NewText: "TITLE", ReplaceAll: tc.all})
				if tc.refused == "" && err != nil || tc.refused != "" && (err == nil || !strings.Contains(err.Error(), tc.refused)) {
					t.Errorf("replaced=%v: %v", replaced, err)
				}
				if data, _ := os.ReadFile(file); string(data) != tc.want {
					t.Errorf("replaced=%v: the file holds %.60q, want %.60q", replaced, data, tc.want)
				}
			}
		})
	}
}

// Edits of one file made at the same time all stay in it.
func TestEditsMadeTogetherAllStay(t *testing.T) {
	file := filepath.Join(t.TempDir(), "a.txt")
	words := strings.Fields("one two three four five six seven eight")
	writeTestFile(t, file, strings.Join(words, "\n"))
	var asked sync.WaitGroup
	asked.Add(len(words))
	// Every edit has read the file before any is allowed.
	c := Command{AllowAnyDir: true, ApproveFile: func(context.Context, FileRequest) error {
		asked.Done()
		asked.Wait()
		return nil
	}}
	var edits sync.WaitGroup
	for _, word := range words {
		edits.Go(func() {
			if _, err := c.editLocalFile(t.Context(), editLocalFileInput{Path: file, OldText: word, NewText: strings.ToUpper(word)}); err != nil {
				t.Error(err)
			}
		})
	}
	edits.Wait()
	if data, _ := os.ReadFile(file); string(data) != strings.ToUpper(strings.Join(words, "\n")) {
		t.Fatalf("the file holds %q", data)
	}
}

// A write shown as creating a file does not replace one that has appeared
// since. An append adds to it.
func TestWriteDoesNotReplaceAFileThatAppearedMeanwhile(t *testing.T) {
	for _, appending := range []bool{false, true} {
		file := filepath.Join(t.TempDir(), "sub", "a.txt")
		shown := ""
		c := Command{AllowAnyDir: true, ApproveFile: func(_ context.Context, r FileRequest) error {
			shown = r.Summary
			writeTestFile(t, file, "theirs\n")
			return nil
		}}
		out, err := c.writeLocalFile(t.Context(), writeLocalFileInput{Path: file, Content: "ours\n", Append: appending})
		data, _ := os.ReadFile(file)
		if appending {
			if err != nil || out.Created || string(data) != "theirs\nours\n" {
				t.Errorf("append: %+v %v, file %q", out, err, data)
			}
			continue
		}
		if !strings.HasPrefix(shown, "create ") {
			t.Errorf("shown as %q", shown)
		}
		if err == nil || !strings.Contains(err.Error(), "not overwritten") || string(data) != "theirs\n" {
			t.Errorf("create: %v, file %q", err, data)
		}
	}
}

// Overwriting leaves nothing of a longer text behind.
func TestWriteReplacesTheWholeFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "a.txt")
	writeTestFile(t, file, "a long first text")
	c := Command{AllowAnyDir: true}
	if out, err := c.writeLocalFile(t.Context(), writeLocalFileInput{Path: file, Content: "short"}); err != nil || out.Created || out.BytesWritten != 5 {
		t.Fatalf("%+v %v", out, err)
	}
	if data, _ := os.ReadFile(file); string(data) != "short" {
		t.Fatalf("the file holds %q", data)
	}
}
