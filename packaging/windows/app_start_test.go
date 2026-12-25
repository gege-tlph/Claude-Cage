package windows

import (
	"os"
	"strings"
	"testing"
)

func desktopSource(t *testing.T, name string) string {
	t.Helper()
	source, err := os.ReadFile("../../desktop/windows/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(source), "\r\n", "\n")
}

// inOrder fails when one of the parts is missing or comes before the one
// listed ahead of it.
func inOrder(t *testing.T, text string, parts ...string) {
	t.Helper()
	at := 0
	for _, part := range parts {
		next := strings.Index(text[at:], part)
		if next < 0 {
			t.Fatalf("%q is missing or not after the part before it", part)
		}
		at += next + len(part)
	}
}

// The desktop tests cover the decision (AppStart) and the repair
// (InstallationRecovery), but cannot build the App's entry point, which needs
// WebView2. It has to take both before anything of its folder is used.
func TestStartRepairsBeforeItOpens(t *testing.T) {
	program := desktopSource(t, "Program.cs")
	inOrder(t, program,
		"if (args is [InstallationRecovery.Argument,", "return InstallationRecovery.Run(interrupted, starter, started, takenOver,",
		"var step = AppStart.Next(startedBy, StartProbes.Real(UpdateWait.InstallPath,",
		"if (step == StartStep.Refused) return 3;",
		"if (step == StartStep.Done) return 0;",
		"if (step == StartStep.InUse)", "InstallationRecovery.SayInUse();", "return 0;",
		"if (step == StartStep.Repair)", "return InstallationRecovery.Begin(UpdateWait.InstallPath, Environment.ProcessPath!,",
		"InterfaceLanguage.Refresh()",
		"if (step == StartStep.OpenAfterUpdate && !UpdateWait.Wait(",
		"new MainWindow()")
}

// The update helper meets an installer that ended halfway in two places: it
// completes or undoes what is left before it goes on with the new version,
// and again before it looks at the installation to restore the old one.
func TestUpdateHelperSettlesInterruptedInstaller(t *testing.T) {
	installer := desktopSource(t, "UpdateInstaller.cs")
	inOrder(t, installer,
		"public static async Task<int> Run(",
		"if (stopped != null && !await CompletedAfterStop(plan)) throw stopped;",
		"EnsureInstallationComplete(plan.Target);",
		"using var installationLock = new Mutex(false, InstallationMutex, out var ownsInstallation);",
		"damaged = (await SettleInterrupted(plan.Target)).Outcome == \"damaged\";",
		"EnsureInstallationComplete(plan.Target);",
		"if (UpdateRecovery.OriginalIntact(plan.Target, backup))",
		"await RestoreBackup(plan.Target, backup, plan.Confirmation, damaged)")
}

// The window of a failed installation stays open while its message sends the
// user to the App, which repairs the installation and needs the lock.
func TestFailedInstallerReleasesTheLock(t *testing.T) {
	source, err := os.ReadFile("Cage.nsi")
	if err != nil {
		t.Fatal(err)
	}
	failed := functionBody(t, string(source), ".onInstFailed")
	inOrder(t, failed, "Call UnpackFailed", "Call WriteInstallDiagnostic",
		`${If} $InstallationMutex != ""`, "kernel32::CloseHandle(p $InstallationMutex)", `StrCpy $InstallationMutex ""`)
	if strings.Contains(failed[strings.Index(failed, "CloseHandle"):], "Call ") {
		t.Fatal("the failed installation goes on without the lock")
	}
	// Closed once: the window's end does not close the handle again.
	inOrder(t, functionBody(t, string(source), ".onGUIEnd"), `${If} $InstallationMutex != ""`, "CloseHandle(p $InstallationMutex)")
}
