package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/cli"
	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/vm"
	"github.com/Lee-xeo/Claude-Cage/internal/workbench"
)

// What the migration plugin runs, for a program of size bytes.
func pluginRun(size int) []string {
	return []string{"run", "--workdir", "/tmp", "python3", "-I", "-c",
		fmt.Sprintf("import sys; exec(compile(sys.stdin.buffer.read(%d), 'restore.py', 'exec'))", size), "--stdin"}
}

func transferRecord(t *testing.T, profile string) workbench.LoginTransfer {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(profile, "login-transfer.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "fake-secret") {
		t.Fatalf("the record has a secret: %s", data)
	}
	var record workbench.LoginTransfer
	if err := json.Unmarshal(data, &record); err != nil {
		t.Fatal(err)
	}
	return record
}

const transferToken = "0123456789abcdef0123456789abcdef0123456789abcdef"

// guestFake is an environment that prints what it is told to.
type guestFake struct {
	status vm.Status
	shell  func(vm.ShellOpts) (int, error)
	shells int
}

func (g *guestFake) Get(_ context.Context, name string) (*vm.Instance, error) {
	if g.status == "" {
		return nil, vm.ErrNotFound
	}
	return &vm.Instance{Name: name, Status: g.status}, nil
}

func (g *guestFake) Shell(_ context.Context, _ string, o vm.ShellOpts) (int, error) {
	g.shells++
	return g.shell(o)
}

func (g *guestFake) open() (transferGuest, error) { return g, nil }

func TestOnlyTheWorkbenchsValueMakesATransfer(t *testing.T) {
	t.Setenv(workbench.LoginTransferEnv, "")
	if token := takeTransferToken(); token != "" {
		t.Fatal("an ordinary run is a transfer", token)
	}
	t.Setenv(workbench.LoginTransferEnv, transferToken)
	if token := takeTransferToken(); token != transferToken {
		t.Fatal(token)
	}
	if _, set := os.LookupEnv(workbench.LoginTransferEnv); set {
		t.Error("the value is passed on")
	}
}

func TestOnlyTheKnownTransferRuns(t *testing.T) {
	change := func(index int, word string) []string {
		args := pluginRun(100)
		args[index] = word
		return args
	}
	guest := &guestFake{status: vm.Running}
	refused := func(profile, token string, args []string) workbench.LoginTransfer {
		var stdout bytes.Buffer
		if code := loginTransfer(t.Context(), profile, token, args, cli.IO{Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: io.Discard}, guest.open); code == 0 || stdout.Len() != 0 {
			t.Errorf("%q: exit %d, %q", args, code, stdout.String())
		}
		return transferRecord(t, profile)
	}
	for name, args := range map[string][]string{
		"another command":      {"run", "cat", "/etc/passwd"},
		"another folder":       change(2, "/home"),
		"another program":      change(3, "bash"),
		"without isolation":    change(4, "-u"),
		"another loader":       change(6, "import sys; exec(sys.stdin.read())"),
		"a loader with more":   change(6, pluginRun(100)[6]+"; import os"),
		"a loader of nothing":  change(6, strings.Replace(pluginRun(100)[6], "100", "0", 1)),
		"another file":         change(6, strings.Replace(pluginRun(100)[6], "restore", "other", 1)),
		"another last word":    change(7, "--file"),
		"one word more":        append(pluginRun(100), "x"),
		"one word less":        pluginRun(100)[:7],
		"an option before":     append([]string{"run", "--tty"}, pluginRun(100)[1:]...),
		"nothing":              {"run"},
		"a program of a novel": pluginRun(10_000_000),
	} {
		if record := refused(t.TempDir(), transferToken, args); record.Result != "failed" || record.Code != "run_refused" || record.ID == "" {
			t.Errorf("%s: %+v", name, record)
		}
	}
	for _, token := range []string{"1", strings.Repeat("g", 48), transferToken + "0", strings.ToUpper(transferToken)} {
		if record := refused(t.TempDir(), token, pluginRun(100)); record.Code != "run_refused" {
			t.Errorf("%q: %+v", token, record)
		}
	}
	// The cloud container has no accounts of its own to move into.
	profile := t.TempDir()
	if err := os.WriteFile(filepath.Join(profile, "container.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if record := refused(profile, transferToken, pluginRun(100)); record.Code != "run_refused" {
		t.Errorf("in a container: %+v", record)
	}
	// It would be the plugin's child, and end with it.
	for _, status := range []vm.Status{"", vm.Stopped} {
		guest.status = status
		if record := refused(t.TempDir(), transferToken, pluginRun(100)); record.Code != "not_running" {
			t.Errorf("environment %q: %+v", status, record)
		}
	}
	if guest.shells != 0 {
		t.Error("something was run", guest.shells)
	}
}

// The whole command: refused before anything is started.
func TestTheRunCommandAsksForTheTransferFirst(t *testing.T) {
	previousLog := diagnostics.Default()
	t.Cleanup(func() { diagnostics.SetDefault(previousLog) })
	path := filepath.Join(t.TempDir(), "config.json")
	config, err := json.Marshal(cage.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, config, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"CAGE_LIMA_CACHE_DIR", "CAGE_LOGICAL_LIMA_HOME", "AGENT_VM_STATE_DIR", "AGENT_VM_LIMA_HOME", "LIMA_HOME"} {
		t.Setenv(name, "")
	}
	t.Setenv(cage.ConfigEnv, path)
	previous := os.Args
	t.Cleanup(func() { os.Args = previous })
	for code, args := range map[string][]string{"run_refused": {"run", "--workdir", "/tmp", "cat", "/etc/hostname"}, "not_running": pluginRun(100)} {
		t.Setenv(workbench.LoginTransferEnv, transferToken)
		os.Args = append([]string{"cage"}, args...)
		if exit := run(); exit != 1 {
			t.Fatal("exit", exit)
		}
		if record := transferRecord(t, filepath.Dir(path)); record.Code != code {
			t.Fatalf("%s: %+v", code, record)
		}
	}
}

func TestTransferPutsItsProgramAheadAndKeepsOnlyTheRecord(t *testing.T) {
	const plugin, request = "plugin's program", `{"account":"fake-secret"}`
	for name, c := range map[string]struct {
		printed string
		exit    int
		err     error
		reply   string
		code    int
		want    workbench.LoginTransfer
	}{
		"restored": {
			printed: "a greeting\n" + `{"reply":{"cookie_count":2},"result":{"op":"restore","account":"aaaaaaaaaaaaaaaaaaaaaaaa","result":"ok","code":"","browser":"restored","claude_code":"","desktop":"failed",` +
				`"failures":{"desktop":"undecryptable","fake-secret":"fake-secret"},"cookies":2,"storage":true,"claude_web":true,"excluded":[{"kind":"indexeddb","count":3},{"kind":"fake-secret","count":1},{"kind":"session_cookies","count":0}],"line":0,"note":"fake-secret"}}` + "\n",
			reply: `{"cookie_count":2}` + "\n",
			want: workbench.LoginTransfer{Op: "restore", Account: strings.Repeat("a", 24), Result: "ok", Browser: "restored", Desktop: "failed", Cookies: 2, Storage: true, ClaudeWeb: true,
				Failures: map[string]string{"desktop": "undecryptable"}, Excluded: []workbench.LoginTransferLeft{{Kind: "indexeddb", Count: 3}}},
		},
		"failed": {
			printed: `{"reply":null,"result":{"op":"restore","account":"","result":"failed","code":"undecryptable","browser":"failed","failures":{"browser":"undecryptable"}}}`,
			exit:    1, code: 1,
			want: workbench.LoginTransfer{Op: "restore", Result: "failed", Code: "undecryptable", Browser: "failed", Failures: map[string]string{"browser": "undecryptable"}},
		},
		"words that are not its own": {
			printed: `{"reply":null,"result":{"op":"fake-secret","account":"fake-secret","result":"fake-secret","code":"fake-secret","browser":"fake-secret"}}`, exit: 1, code: 1,
			want: workbench.LoginTransfer{Result: "failed", Code: "internal", Browser: "failed"},
		},
		"no reply":            {printed: `{"reply":null,"result":{"op":"restore","result":"ok"}}`, code: 1, want: workbench.LoginTransfer{Op: "restore", Result: "failed", Code: "interrupted"}},
		"cut off after it":    {printed: `{"reply":{},"result":{"op":"restore","result":"ok"}}`, exit: 255, code: 255, want: workbench.LoginTransfer{Op: "restore", Result: "failed", Code: "interrupted"}},
		"cut off":             {printed: `{"reply":{"x":"fake-sec`, exit: 255, code: 255, want: workbench.LoginTransfer{Result: "failed", Code: "interrupted"}},
		"nothing":             {exit: 1, code: 1, want: workbench.LoginTransfer{Result: "failed", Code: "interrupted"}},
		"no connection":       {err: errors.New("no ssh"), code: 1, want: workbench.LoginTransfer{Result: "failed", Code: "interrupted"}},
		"nothing and no code": {code: 1, want: workbench.LoginTransfer{Result: "failed", Code: "interrupted"}},
	} {
		t.Run(name, func(t *testing.T) {
			profile := t.TempDir()
			var begun workbench.LoginTransfer
			guest := &guestFake{status: vm.Running, shell: func(o vm.ShellOpts) (int, error) {
				if begun = transferRecord(t, profile); begun.Result != "failed" || begun.Code != "interrupted" {
					t.Errorf("a run cut short would leave %+v", begun)
				}
				program := workbench.LoginTransferProgram()
				want := []string{"python3", "-I", "-c", fmt.Sprintf("import sys; exec(compile(sys.stdin.buffer.read(%d), 'login_transfer.py', 'exec'))", len(program)), fmt.Sprint(len(plugin))}
				if !slices.Equal(o.Args, want) || o.Workdir != "/tmp" || o.Interactive {
					t.Errorf("run %q in %q", o.Args, o.Workdir)
				}
				if got, _ := io.ReadAll(o.Stdin); string(got) != program+plugin+request {
					t.Error("the input is not the program, the plugin's and the request")
				}
				_, _ = io.WriteString(o.Stdout, c.printed)
				return c.exit, c.err
			}}
			var stdout, stderr bytes.Buffer
			code := loginTransfer(t.Context(), profile, transferToken, pluginRun(len(plugin)), cli.IO{Stdin: strings.NewReader(plugin + request), Stdout: &stdout, Stderr: &stderr}, guest.open)
			if code != c.code || stdout.String() != c.reply || stderr.Len() != 0 {
				t.Errorf("code %d, stdout %q, stderr %q", code, stdout.String(), stderr.String())
			}
			record := transferRecord(t, profile)
			if record.Version != 1 || record.ID != begun.ID || record.At == 0 {
				t.Errorf("record %+v", record)
			}
			c.want.Version, c.want.ID, c.want.At = record.Version, record.ID, record.At
			if c.want.Excluded == nil {
				c.want.Excluded = []workbench.LoginTransferLeft{}
			}
			got, _ := json.Marshal(record)
			want, _ := json.Marshal(c.want)
			if !bytes.Equal(got, want) {
				t.Errorf("record %s\n  want %s", got, want)
			}
			if strings.Contains(record.Summary(), "fake") {
				t.Error("the log has a secret")
			}
		})
	}
}

// The program really starts the way it is sent, on this computer's Python.
func TestTransferProgramStarts(t *testing.T) {
	python := ""
	for _, name := range []string{"python3", "python"} {
		if path, err := exec.LookPath(name); err == nil && exec.Command(path, "-c", "import sys, sqlite3; sys.exit(sys.version_info < (3, 11))").Run() == nil {
			python = path
			break
		}
	}
	if python == "" {
		t.Skip("no Python 3.11")
	}
	profile, home := t.TempDir(), t.TempDir()
	account := strings.Repeat("a", 24)
	folder := filepath.Join(home, ".local", "share", "desktop-profiles", account, "home", ".config", "chromium", "Default")
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "Cookies"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	guest := &guestFake{status: vm.Running, shell: func(o vm.ShellOpts) (int, error) {
		cmd := exec.Command(python, o.Args[1:]...)
		cmd.Env = append(os.Environ(), "HOME="+home, "USERPROFILE="+home)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = o.Stdin, o.Stdout, os.Stderr
		return 0, cmd.Run()
	}}
	var stdout bytes.Buffer
	input := "# the plugin's" + `{"operation":"inventory","browser":"` + account + `","desktop":"","code":""}`
	code := loginTransfer(t.Context(), profile, transferToken, pluginRun(len("# the plugin's")), cli.IO{Stdin: strings.NewReader(input), Stdout: &stdout, Stderr: io.Discard}, guest.open)
	if code != 0 || strings.TrimSpace(stdout.String()) != `{"keyrings": ["`+account+`"]}` {
		t.Fatal(code, stdout.String())
	}
	if record := transferRecord(t, profile); record.Result != "ok" || record.Op != "inventory" || record.Account != account {
		t.Fatalf("%+v", record)
	}
}
