//go:build !windows

package workbench

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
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
	// macOS has no namespaces: the login is read without them there, and the
	// isolation has its own tests (account_probe_test.go).
	_, namespaces := exec.LookPath("unshare")
	mobileTestSSHRewrite(t, s, home, []string{"HOME=" + home, "PATH=/usr/bin:/bin:/usr/local/bin"}, func(command string) string {
		if runtime.GOOS == "darwin" && namespaces != nil {
			// Both as they are inside the quoted script of the login shell.
			quoted := func(script string) string { return strings.ReplaceAll(script, "'", `'"'"'`) }
			command = strings.ReplaceAll(command, quoted(offlineNamespaceScript()), quoted(accountNamespaceRunPayload))
		}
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
		if _, _, err := s.prepareTerminalConversation(project, record.Account, id, nil, "", ""); err != errClaudeNeedsLogin {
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
	script, resumed, err := s.prepareTerminalConversation(project, record.Account, id, nil, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if resumed.CLIID != record.CLIID || resumed.GuestConfig != record.GuestConfig || resumed.Account.GuestID != a.ProfileID || !strings.Contains(script, `"resume":"`+record.CLIID+`"`) || !strings.Contains(script, "ACCOUNT_SUBJECT="+claudeIdentityHash("three@example.test", "team")) || strings.Contains(script, a.subject()) {
		t.Fatalf("unexpected resumed session: %s", script)
	}
}

// The import chosen with 更换绑定账号 runs once the original Desktop is signed
// in to the new identity, moves only the local index, and never brings back
// an entry deleted after it ran (upstream d9349f03).
func TestRebindImportsOnlyOnOriginalDesktopLogin(t *testing.T) {
	for _, instance := range []string{"default", strings.Repeat("d", 24)} {
		t.Run(instance, func(t *testing.T) {
			s, list := usageServer(t, 1)
			a := &list.Accounts[0]
			a.Organization = "00000000-0000-0000-0000-000000000002"
			a.DesktopInstanceID = instance
			a.DesktopStatus = "ready"
			a.Status = "changed"
			old := a.subject()
			next := claudeGuestSnapshot{LoggedIn: true, Email: "new@example.test", Organization: "00000000-0000-0000-0000-000000000004"}
			home, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			mobileTestSSHRewrite(t, s, home, []string{"HOME=" + home, "PATH=/usr/bin:/bin:/usr/local/bin"}, func(cmd string) string {
				return strings.ReplaceAll(cmd, "/run/desktop-", home+"/run/desktop-")
			})
			put := func(name, body string) {
				p := filepath.Join(home, name)
				if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(body), 0600); err != nil {
					t.Fatal(err)
				}
			}
			root, profile, run := "", ".config/Claude/", "session"
			if instance != "default" {
				base := ".local/share/desktop-profiles/" + instance + "/"
				root, profile, run = base+"home/", base+"data/", instance
			}
			sourceUser, user, cli := "00000000-0000-0000-0000-000000000001", "00000000-0000-0000-0000-000000000003", "00000000-0000-0000-0000-000000000005"
			index := profile + "claude-code-sessions/"
			name := "/local_" + cli + ".json"
			put(index+sourceUser+"/"+a.Organization+name, `{"sessionId":"local_`+cli+`","cliSessionId":"`+cli+`","title":"Old title","cwd":"/work","permissionMode":"bypassPermissions"}`)
			dest := filepath.Join(home, index+user+"/"+next.Organization+name)
			cfg := ".local/share/workbench/claude-accounts/" + a.guestID() + "/config/"
			put(cfg+"projects/-work/"+cli+".jsonl", "original transcript")
			put(cfg+".claude.json", `{"oauthAccount":{"emailAddress":"`+next.Email+`","organizationUuid":"`+next.Organization+`","accountUuid":"`+user+`"}}`)
			put(root+".local/state/desktop-identities/"+old, sourceUser)
			put("run/desktop-"+run+"/account.json", `{"logged_in":true,"email":"`+next.Email+`","organization":"`+next.Organization+`"}`)
			if err := s.saveClaudeAccounts(list); err != nil {
				t.Fatal(err)
			}
			s.claudeAccounts.probe = func(context.Context, string) (claudeGuestSnapshot, error) { return next, nil }
			s.claudeAccounts.rebindLogin = func(context.Context, string, string) (claudeGuestSnapshot, error) { return next, nil }
			preview, err := s.rebindClaudeAccount(t.Context(), claudeAccountInput{Action: "preview_rebind", ID: a.ID})
			if err != nil {
				t.Fatal(err)
			}
			if _, err = s.rebindClaudeAccount(t.Context(), claudeAccountInput{Action: "rebind", ID: a.ID, Identity: preview.Identity, ImportDesktopHistory: true}); err != nil {
				t.Fatal(err)
			}
			observe := func(login claudeGuestSnapshot) {
				t.Helper()
				if err := s.reconcileDesktops(t.Context(), map[string]desktopObservation{instance: {Generation: 21, Running: true, Identity: &login}}); err != nil {
					t.Fatal(err)
				}
			}
			wrong := next
			wrong.Organization = a.Organization
			observe(wrong)
			if _, err := os.Stat(dest); !os.IsNotExist(err) {
				t.Fatal("import before matching organization")
			}
			observe(next)
			current, err := s.loadClaudeAccounts()
			if err != nil {
				t.Fatal(err)
			}
			owner := current.desktopOwner(instance)
			event := desktopObservation{Running: true, Generation: 21, Identity: &next}
			if !owner.needsHistoryReload(event) {
				t.Fatal("no reload offered for cached history")
			}
			event.Generation++
			if owner.needsHistoryReload(event) {
				t.Fatal("offered to restart a new window")
			}
			data, err := os.ReadFile(dest)
			if err != nil || !strings.Contains(string(data), "Old title") || strings.Contains(string(data), "bypass") {
				t.Fatalf("unexpected import %q %v", data, err)
			}
			if err := os.Remove(dest); err != nil {
				t.Fatal(err)
			}
			observe(next)
			if _, err := os.Stat(dest); !os.IsNotExist(err) {
				t.Fatal("resurrected a deleted entry")
			}
		})
	}
}
