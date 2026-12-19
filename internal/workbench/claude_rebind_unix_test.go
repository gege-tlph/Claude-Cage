//go:build !windows

package workbench

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The channel launch resumes the old transcript under the login confirmed by
// 更换绑定账号, across more than one change (upstream 1374c0a0).
func TestRebindResumesOriginalClaudeTranscript(t *testing.T) {
	s, id, project := metadataFixture(t)
	home, _ := filepath.EvalSymlinks(t.TempDir())
	// The shipped account helper runs against a CLI fixture, through the SSH transport.
	helper, err := filepath.Abs("../cage/claude-account.py")
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(home, ".local/bin")
	if err = os.MkdirAll(bin, 0700); err != nil {
		t.Fatal(err)
	}
	cli := `#!/bin/sh
test "$1 $2" = "auth status" || exit 1
printf '{"configDirectory":"%s","loggedIn":true,"authMethod":"claude.ai","apiProvider":"firstParty","email":"%s","orgId":"team"}' "$CLAUDE_CONFIG_DIR" "$(cat "$HOME/email")"
`
	if err = os.WriteFile(filepath.Join(bin, "claude"), []byte(cli), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(helper, filepath.Join(home, "account.py")); err != nil {
		t.Fatal(err)
	}
	mobileTestSSHRewrite(t, s, home, []string{"HOME=" + home, "PATH=/usr/bin:/bin:/usr/local/bin"}, func(command string) string {
		return strings.ReplaceAll(command, "/usr/local/libexec/claude-account", "/usr/bin/python3 ./account.py")
	})
	a := claudeAccount{ID: strings.Repeat("a", 24), ProfileID: strings.Repeat("b", 24), Email: "one@example.test", Organization: "team", Status: "ready", Source: "managed", Label: "Work", Enabled: true}
	if err := s.saveClaudeAccounts(claudeAccountList{Accounts: []claudeAccount{a}}); err != nil {
		t.Fatal(err)
	}
	record, err := s.mobileCLI.record(s.profile, id)
	if err != nil {
		t.Fatal(err)
	}
	record.Account = claudeSelection{ID: a.ID, GuestID: a.ProfileID, Subject: a.subject()}
	record.GuestConfig = "/home/user/.local/share/workbench/claude-accounts/" + a.ProfileID + "/config"
	record.Resume = true
	if err := writePrivate(mobileRecordPath(s.profile, id), record); err != nil {
		t.Fatal(err)
	}
	for _, email := range []string{"two@example.test", "three@example.test"} {
		if err := os.WriteFile(filepath.Join(home, "email"), []byte(email), 0600); err != nil {
			t.Fatal(err)
		}
		if err := s.confirmClaudeLogin(t.Context(), a.ID); err != nil {
			t.Fatal(err)
		}
		// Not before the change is confirmed.
		if _, _, err := s.prepareTerminalConversation(project, record.Account, id, nil, ""); err != errClaudeNeedsLogin {
			t.Fatalf("resumed before 更换绑定账号: %v", err)
		}
		preview, err := s.rebindClaudeAccount(t.Context(), claudeAccountInput{ID: a.ID, Action: "preview_rebind"})
		if err != nil || preview.Email != email {
			t.Fatalf("no preview: %+v %v", preview, err)
		}
		if _, err := s.rebindClaudeAccount(t.Context(), claudeAccountInput{ID: a.ID, Action: "rebind", Identity: preview.Identity}); err != nil {
			t.Fatal(err)
		}
	}
	script, resumed, err := s.prepareTerminalConversation(project, record.Account, id, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if resumed.CLIID != record.CLIID || resumed.GuestConfig != record.GuestConfig || resumed.Account.GuestID != a.ProfileID || !strings.Contains(script, `"resume":"`+record.CLIID+`"`) || !strings.Contains(script, "ACCOUNT_SUBJECT="+claudeIdentityHash("three@example.test", "team")) || strings.Contains(script, a.subject()) {
		t.Fatalf("unexpected resumed session: %s", script)
	}
}
