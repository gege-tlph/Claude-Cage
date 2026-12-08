package windows

import (
	"os"
	"strings"
	"testing"
)

// Issue #488: a silent installer that reached the NSIS script exited 2 with
// {"phase":"unpacking_application","status":"failed","helperExit":""}.
// NSIS 3.13's File instruction returns EXEC_ERROR on a hard failure and does
// not continue, so a check placed after File /r cannot see that abort.
// WriteUninstaller only sets the error flag and does continue. The two steps
// have to be marked before each instruction, and a silent run without
// /DIAGNOSTICS= still has to leave the same JSON record.
func TestSilentInstallerDistinguishesUnpackFromUninstaller(t *testing.T) {
	source, err := os.ReadFile("Cage.nsi")
	if err != nil {
		t.Fatal(err)
	}
	text := string(source)
	diagnostic := functionBody(t, text, "WriteInstallDiagnostic")
	uninstall := functionBody(t, text, "un.WriteInstallDiagnostic")
	if strings.Contains(uninstall, "Cage-setup-diagnostics.json") {
		t.Fatal("uninstall diagnostics are outside this installer change")
	}
	chosen := strings.Index(diagnostic, "$DiagnosticFile")
	silent := strings.Index(diagnostic, "${Silent}")
	fallback := strings.Index(diagnostic, `$TEMP\Cage-setup-diagnostics.json`)
	if chosen < 0 || silent < 0 || fallback < 0 || chosen > silent || silent > fallback {
		t.Fatal("silent setup without /DIAGNOSTICS= does not keep the same JSON record under TEMP")
	}
	// This fork appends $UnpackReport (inspect-stage, #488) to the record.
	if !strings.Contains(diagnostic, `{"phase":"$InstallPhase","status":"$InstallOutcome","helperExit":"$HelperExit"`) {
		t.Fatal("diagnostic record no longer reports phase, status, and helperExit")
	}

	section := sectionBody(t, text, `Section "Cage" Main`)
	unpack := strings.Index(section, `StrCpy $HelperExit "unpack_files"`)
	fileWindows := strings.Index(section, `File /r "${APP_DIR}\*"`)
	fileUnix := strings.Index(section, `File /r "${APP_DIR}/*"`)
	uninstaller := strings.Index(section, `StrCpy $HelperExit "write_uninstaller"`)
	write := strings.Index(section, `WriteUninstaller "$StageDir\Uninstall.exe"`)
	if unpack < 0 || fileWindows < 0 || fileUnix < 0 || uninstaller < 0 || write < 0 {
		t.Fatal("payload extraction and WriteUninstaller are not marked as separate steps")
	}
	if !(unpack < fileWindows && fileWindows < fileUnix && fileUnix < uninstaller && uninstaller < write) {
		t.Fatal("unpack_files must be recorded before File /r, and write_uninstaller only after that copy returns")
	}
	// The patch-update branch (UPDATE_ONLY) before File /r has aborts of its
	// own; count from the copy on.
	aborts := strings.Count(section[fileUnix:], `Abort "$(CageSetupUnpack)"`)
	if aborts != 2 {
		t.Fatalf("each step needs its own unpack failure abort, got %d", aborts)
	}
	firstAbort := fileUnix + strings.Index(section[fileUnix:], `Abort "$(CageSetupUnpack)"`)
	if firstAbort < fileUnix || firstAbort > uninstaller {
		t.Fatal("the extraction error check must sit between File /r and the uninstaller step")
	}
	secondAbort := strings.LastIndex(section, `Abort "$(CageSetupUnpack)"`)
	if secondAbort < write {
		t.Fatal("WriteUninstaller failure must abort on its own")
	}
	if strings.Contains(section[write:secondAbort], `File /r`) {
		t.Fatal("the uninstaller check still covers payload extraction")
	}
	next := strings.Index(section, `InstallPhase "detecting_webview_runtime"`)
	if next < secondAbort || !strings.Contains(section[secondAbort:next], `StrCpy $HelperExit ""`) {
		t.Fatal("a successful uninstaller write must not leave that step on later phases")
	}
}

// Issue #1646: the staging step failed with only
// {"phase":"creating_staging_directory","helperExit":"cannot_create_staging_directory"},
// so a security product denying writes to the installer could not be told
// apart from a read-only folder. The failing Win32 step and its error code
// are kept (from open contribution #1647; the helper fallback is not taken).
func TestStagingFailureRecordsWin32Step(t *testing.T) {
	source, err := os.ReadFile("Cage.nsi")
	if err != nil {
		t.Fatal(err)
	}
	text := string(source)
	if !strings.Contains(text, "Var StageError") {
		t.Fatal("the staging failure reason needs a script variable")
	}
	if strings.Index(text, "Var StageError") > strings.Index(text, `!include "CageInstallerLanguages.nsh"`) {
		t.Fatal("StageError must be declared before the language strings that show it")
	}
	section := sectionBody(t, text, `Section "Cage" Main`)
	create := strings.Index(section, `!insertmacro CreateCageStage "$0\" $StageDir`)
	abort := strings.Index(section, `Abort "$(CageSetupStage)"`)
	if create < 0 || abort < create || !strings.Contains(section[create:abort], `StrCpy $HelperExit "cannot_create_staging_directory/$StageError"`) {
		t.Fatal("a staging failure must keep the Win32 step in helperExit")
	}

	include, err := os.ReadFile("CageInstallerDirectory.nsh")
	if err != nil {
		t.Fatal(err)
	}
	directory := string(include)
	for _, step := range []string{"gettempfilename:", "deletefile:", "createdirectory:"} {
		if !strings.Contains(directory, step) {
			t.Fatalf("the %s step is not named in helperExit", strings.TrimSuffix(step, ":"))
		}
	}
	if strings.Count(directory, "?e'") != 3 {
		t.Fatal("each Win32 call must capture its own error code")
	}
	// GetTempFileName creates the file; it has to go before the directory
	// takes its name, or CreateDirectoryW always fails with 183.
	temp := strings.Index(directory, "kernel32::GetTempFileNameW")
	remove := strings.Index(directory, "kernel32::DeleteFileW")
	mkdir := strings.Index(directory, "kernel32::CreateDirectoryW")
	if temp < 0 || !(temp < remove && remove < mkdir) {
		t.Fatal("the temporary name must be released before the staging directory is created")
	}

	languages, err := os.ReadFile("CageInstallerLanguages.nsh")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(languages), "\n") {
		if strings.HasPrefix(line, "LangString CageSetupStage ") && !strings.Contains(line, "$StageError") {
			t.Fatalf("the staging message does not show the reason: %s", line)
		}
	}
}

func functionBody(t *testing.T, text, name string) string {
	t.Helper()
	marker := "Function " + name + "\n"
	start := strings.Index(text, marker)
	if start < 0 {
		t.Fatalf("missing %s", strings.TrimSpace(marker))
	}
	rest := text[start:]
	end := strings.Index(rest, "\nFunctionEnd")
	if end < 0 {
		t.Fatalf("%s has no FunctionEnd", name)
	}
	return rest[:end]
}

func sectionBody(t *testing.T, text, name string) string {
	t.Helper()
	start := strings.Index(text, name+"\n")
	if start < 0 {
		t.Fatalf("missing %s", name)
	}
	rest := text[start:]
	end := strings.Index(rest, "\nSectionEnd")
	if end < 0 {
		t.Fatalf("%s has no SectionEnd", name)
	}
	return rest[:end]
}
