package workbench

import (
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

var caffeinateAssertion = regexp.MustCompile(`pid ([0-9]+)\(caffeinate\):[^\n]*PreventUserIdleSystemSleep`)

// ownAwakeAssertion is the process of this test's that keeps the Mac awake
// now, or 0.
func ownAwakeAssertion(t *testing.T) int {
	t.Helper()
	out, err := exec.Command("/usr/bin/pmset", "-g", "assertions").Output()
	if err != nil {
		t.Fatal(err)
	}
	for _, match := range caffeinateAssertion.FindAllStringSubmatch(string(out), -1) {
		holder, _ := strconv.Atoi(match[1])
		for pid := holder; pid > 1; {
			if pid == os.Getpid() {
				return holder
			}
			parent, err := exec.Command("/bin/ps", "-o", "ppid=", "-p", strconv.Itoa(pid)).Output()
			if err != nil {
				break
			}
			pid, _ = strconv.Atoi(strings.TrimSpace(string(parent)))
		}
	}
	return 0
}

// The whole way on the Mac itself: the setting, the look into the environment
// over SSH, and the system's own list of what keeps it awake.
func TestAgentAwakeKeepsThisMacAwake(t *testing.T) {
	s := testServer(t)
	home := t.TempDir()
	mobileTestSSH(t, s, home, []string{"HOME=" + home, "PATH=/usr/bin:/bin"})
	if err := writePrivate(filepath.Join(s.instanceDir(), "cage-running.json"), map[string]int{"pid": os.Getpid()}); err != nil {
		t.Fatal(err)
	}
	s.ready = true
	answer := filepath.Join(home, "activity.json")
	if err := os.WriteFile(answer, []byte(`{"bootId":"c2204589-f95e-4f93-bbba-7c61c5cb3f21","unknown":false,"terminals":[],"tasks":[{"id":"8fa3478fa1c4b95db386fac0bf340014","state":"running"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	probe := agentActivityProbe
	agentActivityProbe = []byte("print(open(" + strconv.Quote(answer) + ").read())\n")
	t.Cleanup(func() { s.stopAgentAwake(false); agentActivityProbe = probe })

	if holder := ownAwakeAssertion(t); holder != 0 {
		t.Fatal("already kept awake by", holder)
	}
	if reply := desktopRequestForTest(s, http.MethodPost, "/api/agent-awake", []byte(`{"enabled":true,"pairedMode":"always"}`)); reply.Code != 200 {
		t.Fatal(reply.Code, reply.Body.String())
	}
	deadline := time.Now().Add(20 * time.Second)
	for ownAwakeAssertion(t) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("a running agent does not keep the Mac awake", desktopRequestForTest(s, http.MethodGet, "/api/agent-awake", nil).Body)
		}
		time.Sleep(50 * time.Millisecond)
	}
	var view agentAwakeView
	if err := json.Unmarshal(desktopRequestForTest(s, http.MethodGet, "/api/agent-awake", nil).Body.Bytes(), &view); err != nil || !view.Active || view.Reason != "running" {
		t.Fatalf("%+v %v", view, err)
	}
	// An environment that stops, as the service itself, lets it sleep at once.
	s.stopAgentAwake(true)
	if holder := ownAwakeAssertion(t); holder != 0 {
		t.Fatal("still kept awake by", holder)
	}
}

// A terminal opened on this Mac carries the ID its Codex is known by, and what
// that Codex reports there is read.
func TestAgentAwakeReadsTheTerminalOfACodex(t *testing.T) {
	s, _, project := metadataFixture(t)
	s.ready = true
	s.projectShares = map[string]*projectShare{project: {done: make(chan struct{})}}
	home := settledTempDir(t)
	mobileTestSSH(t, s, home, []string{"HOME=" + home, "PATH=/usr/bin:/bin"})
	t.Cleanup(s.terminals.closeAll)
	terminal, err := s.createTerminal(terminalRequest{Workspace: project, Kind: "shell"})
	if err != nil {
		t.Fatal(err)
	}
	status := func() terminalProgramStatus {
		terminal.mu.Lock()
		defer terminal.mu.Unlock()
		return terminal.programStatus
	}
	id := status().id
	if len(id) != 32 {
		t.Fatalf("terminal ID %q", id)
	}
	output := terminal.subscribe()
	defer output.Close()
	if err := terminal.enqueueInput(t.Context(), `printf '\033]7501;state=blocked:app=codex:kind=permission\007id:%s.' "$TERM_SESSION_ID"`+"\r"); err != nil {
		t.Fatal(err)
	}
	readTerminalUntil(t, output, "id:"+id+".")
	if got := status(); got.state != "approval" {
		t.Fatalf("status %+v", got)
	}
}
