package windows

import (
	"encoding/json"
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

// Issue #1539: an update to 0.2.5 stopped at checking_destination with
// application_file_in_use while another process held the bundled
// resources\runtime\qemu\qemu-system-x86_64.exe. Cage's VMs were already
// stopped, yet the only advice was to stop Cage. The record and the abort text
// now name the known relative image; the probe cannot identify an owner, so no
// process is named, and the three-field record is unchanged otherwise.
func TestBusyApplicationImageIsReported(t *testing.T) {
	source, err := os.ReadFile("Cage.nsi")
	if err != nil {
		t.Fatal(err)
	}
	text := string(source)
	if !strings.Contains(text, "\nVar BusyImageJson\n") {
		t.Fatal("missing the JSON spelling of the busy image")
	}
	if strings.Index(text, "\nVar BusyImageJson\n") > strings.Index(text, `!include "CageInstallerLanguages.nsh"`) {
		t.Fatal("busy image variables must exist before the language strings that use them")
	}

	probe := macroBody(t, text, "ProbeStopped FILE")
	if !strings.Contains(probe, `!searchreplace CAGE_BUSY_IMAGE_JSON "${FILE}" "\" "\\"`) ||
		!strings.Contains(probe, `StrCpy $BusyImageJson "${CAGE_BUSY_IMAGE_JSON}"`) ||
		!strings.Contains(probe, `StrCpy $BusyImage "${FILE}"`) {
		t.Fatal("ProbeStopped does not keep a JSON-escaped copy of the busy relative image")
	}
	for _, forbidden := range []string{"OpenProcess", "TerminateProcess", "EnumProcesses", "taskkill", "Restart Manager", "RmGetList"} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("installer must not enumerate or stop other processes (%s)", forbidden)
		}
	}
	for _, name := range []string{"CheckStopped FILE", "ProbeApplicationStopped"} {
		body := macroBody(t, text, name)
		reset := strings.Index(body, `StrCpy $BusyImageJson ""`)
		first := strings.Index(body, "!insertmacro ProbeStopped")
		if reset < 0 || first < 0 || reset > first {
			t.Fatalf("%s must clear the previous busy image before probing", name)
		}
	}
	check := macroBody(t, text, "CheckStopped FILE")
	if !strings.Contains(check, "!ifdef __UNINSTALL__\n    ; un.onInit has no failure callback after Abort; record the busy file here.\n    StrCpy $InstallOutcome \"failed\"\n    Call un.WriteInstallDiagnostic\n!endif") {
		t.Fatal("the uninstaller does not record the busy image before its onInit abort")
	}
	if !strings.Contains(check, `Abort "$(CageSetupStop)"`) || !strings.Contains(check, `StrCpy $HelperExit "application_file_in_use"`) {
		t.Fatal("CheckStopped changed its helperExit or still allows replacement of a busy image")
	}

	images := probedImages(t, macroBody(t, text, "ProbeApplicationStopped"))
	// The bundled Python is in use while the migration plugin runs.
	if len(images) != 5 || images[3] != `resources\runtime\qemu\qemu-system-x86_64.exe` || images[4] != `resources\runtime\python\python.exe` {
		t.Fatalf("unexpected probed images %q", images)
	}
	for _, image := range images {
		if strings.ContainsAny(image, "\":/$\r\n\t") || strings.HasPrefix(image, `\`) || strings.Contains(image, "..") {
			t.Fatalf("%q is not a plain relative application path", image)
		}
		if strings.Count(text, `!insertmacro CheckStopped "`+image+`"`) != 2 {
			t.Fatalf("%q is rechecked but not checked at checking_destination and by the uninstaller", image)
		}
	}
	updater, err := os.ReadFile("../../desktop/windows/UpdateInstaller.cs")
	if err != nil {
		t.Fatal(err)
	}
	for _, image := range images {
		literal := `"` + image + `"`
		if strings.Contains(image, `\`) {
			literal = `@"` + image + `"`
		}
		if !strings.Contains(string(updater), literal) {
			t.Fatalf("UpdateInstaller.ProbedApplicationFiles does not accept %q", image)
		}
	}

	// The installer's record also carries the fork's unpack report (#488).
	for name, unpack := range map[string]string{"WriteInstallDiagnostic": "$UnpackReport", "un.WriteInstallDiagnostic": ""} {
		busy := `{"phase":"$InstallPhase","status":"$InstallOutcome","helperExit":"$HelperExit"` + unpack + `,"busyFile":"$BusyImageJson"}`
		plain := `{"phase":"$InstallPhase","status":"$InstallOutcome","helperExit":"$HelperExit"` + unpack + `}`
		body := functionBody(t, text, name)
		guard := strings.Index(body, `${If} $BusyImageJson != ""`)
		withFile := strings.Index(body, busy)
		without := strings.Index(body, plain)
		if guard < 0 || withFile < guard || without < withFile {
			t.Fatalf("%s must add busyFile only while an image is busy and keep the plain record otherwise", name)
		}
	}
	// NSIS substitutes the variables verbatim; the result must stay valid JSON
	// and decode back to the relative Windows path. $UnpackReport is empty
	// unless the payload did not unpack.
	busyRecord := `{"phase":"$InstallPhase","status":"$InstallOutcome","helperExit":"$HelperExit"$UnpackReport,"busyFile":"$BusyImageJson"}`
	for _, image := range images {
		escaped := strings.ReplaceAll(image, `\`, `\\`)
		for _, helperExit := range []string{"application_file_in_use", "application_file_in_use/complete:1"} {
			record := strings.NewReplacer("$InstallPhase", "rechecking_running_application", "$InstallOutcome", "failed",
				"$HelperExit", helperExit, "$UnpackReport", "", "$BusyImageJson", escaped).Replace(busyRecord)
			var decoded map[string]string
			if err := json.Unmarshal([]byte(record), &decoded); err != nil {
				t.Fatalf("record for %q is not JSON: %v", image, err)
			}
			if decoded["busyFile"] != image || decoded["helperExit"] != helperExit || decoded["phase"] != "rechecking_running_application" || decoded["status"] != "failed" || len(decoded) != 4 {
				t.Fatalf("record for %q decoded as %v", image, decoded)
			}
			if len(record)+2 > 16384 {
				t.Fatal("record exceeds the consumer byte limit")
			}
		}
	}

	section := sectionBody(t, text, `Section "Cage" Main`)
	recheck := strings.Index(section, `!insertmacro InstallPhase "rechecking_running_application"`)
	probeAgain := strings.Index(section, "!insertmacro ProbeApplicationStopped")
	inUse := strings.Index(section, `StrCpy $HelperExit "application_file_in_use"`)
	if inUse < 0 {
		t.Fatal("rechecking_running_application no longer reports application_file_in_use")
	}
	written := strings.Index(section[inUse:], "Call WriteInstallDiagnostic")
	finish := strings.Index(section[inUse:], "Call FinishCancelledUpgrade")
	abort := strings.Index(section[inUse:], `Abort "$(CageSetupStop)"`)
	if recheck < 0 || probeAgain < recheck || inUse < probeAgain || written < 0 || finish < written || abort < finish {
		t.Fatal("rechecking_running_application must record the busy image before cancelling the upgrade")
	}
	destination := strings.Index(section, `!insertmacro InstallPhase "checking_destination"`)
	if destination < 0 || !strings.Contains(section[destination:], "Call CheckDestination") {
		t.Fatal("checking_destination no longer runs CheckDestination")
	}

	languages, err := os.ReadFile("CageInstallerLanguages.nsh")
	if err != nil {
		t.Fatal(err)
	}
	stops := 0
	for _, line := range strings.Split(string(languages), "\n") {
		if strings.HasPrefix(line, "LangString CageSetupStop ") {
			stops++
			if strings.Count(line, "$BusyImage") != 1 || !strings.Contains(line, "Cage") {
				t.Fatalf("CageSetupStop must name the busy image once: %s", line)
			}
		}
	}
	// Counts both MUI_LANGUAGE and MUI_LANGUAGEEX.
	if count := strings.Count(string(languages), "!insertmacro MUI_LANGUAGE"); stops != count {
		t.Fatalf("CageSetupStop has %d translations for %d languages", stops, count)
	}
}

func macroBody(t *testing.T, text, name string) string {
	t.Helper()
	marker := "!macro " + name + "\n"
	start := strings.Index(text, marker)
	if start < 0 {
		t.Fatalf("missing %s", strings.TrimSpace(marker))
	}
	rest := text[start:]
	end := strings.Index(rest, "\n!macroend")
	if end < 0 {
		t.Fatalf("%s has no !macroend", name)
	}
	return rest[:end]
}

func probedImages(t *testing.T, body string) []string {
	t.Helper()
	var images []string
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if rest, ok := strings.CutPrefix(line, `!insertmacro ProbeStopped "`); ok {
			images = append(images, strings.TrimSuffix(rest, `"`))
		}
	}
	return images
}

// Issue #488 (report of 12-03): an installer moved out of a Low-labelled
// download folder runs at low integrity. Every exclusive-write probe then
// fails with 5 (access denied), and the installer said the program file was
// in use; with no installation the staging step failed with
// gettempfilename:5. Only 32 and 33 mean another program holds an image; any
// other error is reported with its code, and a low-integrity installer stops
// in .onInit before either step.
func TestProbeTellsBusyFromNotWritable(t *testing.T) {
	source, err := os.ReadFile("Cage.nsi")
	if err != nil {
		t.Fatal(err)
	}
	text := string(source)
	languagesAt := strings.Index(text, `!include "CageInstallerLanguages.nsh"`)
	for _, name := range []string{"DeniedImage", "DeniedImageJson", "ProbeError", "InstallerIntegrity"} {
		at := strings.Index(text, "\nVar "+name+"\n")
		if at < 0 || at > languagesAt {
			t.Fatalf("Var %s must be declared before the language strings that use it", name)
		}
	}

	probe := macroBody(t, text, "ProbeStopped FILE")
	loopEnd := strings.Index(probe, "${Loop}")
	keep := strings.Index(probe, "StrCpy $ProbeError $2")
	restore := strings.Index(probe[max(keep, 0):], "Pop $2\n    Pop $1")
	if loopEnd < 0 || keep < loopEnd || restore < 0 {
		t.Fatal("the probe's Win32 error must be kept before $2 is restored")
	}
	sharing := strings.Index(probe, "${If} $ProbeError == 32\n      ${OrIf} $ProbeError == 33")
	busy := strings.Index(probe, `StrCpy $BusyImage "${FILE}"`)
	other := strings.Index(probe, "${Else}\n        StrCpy $DeniedImage \"${FILE}\"")
	if sharing < 0 || busy < sharing || other < busy {
		t.Fatal("only sharing and lock violations may report an image as in use")
	}
	if !strings.Contains(probe, `!searchreplace CAGE_DENIED_IMAGE_JSON "${FILE}" "\" "\\"`) ||
		!strings.Contains(probe, `StrCpy $DeniedImageJson "${CAGE_DENIED_IMAGE_JSON}"`) {
		t.Fatal("the image that cannot be written needs a JSON-escaped copy")
	}
	if !strings.Contains(probe, "${If} $BusyImage == \"\"\n  ${AndIf} $DeniedImage == \"\"") {
		t.Fatal("probing must stop at the first busy or unwritable image")
	}
	for _, name := range []string{"CheckStopped FILE", "ProbeApplicationStopped"} {
		body := macroBody(t, text, name)
		reset := strings.Index(body, `StrCpy $DeniedImageJson ""`)
		first := strings.Index(body, "!insertmacro ProbeStopped")
		if reset < 0 || first < 0 || reset > first {
			t.Fatalf("%s must clear the previous unwritable image before probing", name)
		}
	}

	const notWritable = `StrCpy $HelperExit "application_file_not_writable/$DeniedImageJson:$ProbeError"`
	check := macroBody(t, text, "CheckStopped FILE")
	denied := strings.Index(check, "${ElseIf} $DeniedImage != \"\"")
	if denied < 0 || !strings.Contains(check[denied:], notWritable) {
		t.Fatal("CheckStopped does not report an unwritable image apart from a busy one")
	}
	uninstall := check[denied:]
	for _, want := range []string{"Call un.WriteInstallDiagnostic", `Abort "$(CageUninstallWriteDenied)"`, `Abort "$(CageSetupWriteDenied)"`, "$(CageSetupWriteDeniedFix)\" /SD IDOK"} {
		if !strings.Contains(uninstall, want) {
			t.Fatalf("CheckStopped's unwritable branch lacks %s", want)
		}
	}

	section := sectionBody(t, text, `Section "Cage" Main`)
	recheck := strings.Index(section, "!insertmacro ProbeApplicationStopped")
	again := strings.Index(section, "${If} $DeniedImage != \"\"")
	if recheck < 0 || again < recheck {
		t.Fatal("rechecking_running_application ignores an unwritable image")
	}
	rest := section[again:]
	record := strings.Index(rest, notWritable)
	written := strings.Index(rest, "Call WriteInstallDiagnostic")
	finish := strings.Index(rest, "Call FinishCancelledUpgrade")
	abort := strings.Index(rest, `Abort "$(CageSetupWriteDenied)"`)
	if record < 0 || written < record || finish < written || abort < finish {
		t.Fatal("an unwritable image at rechecking_running_application must be recorded before the upgrade is cancelled")
	}

	// The record stays JSON with the escaped image and the error code.
	plain := `{"phase":"$InstallPhase","status":"$InstallOutcome","helperExit":"$HelperExit"$UnpackReport}`
	for _, image := range []string{"Cage.exe", `resources\runtime\qemu\qemu-system-x86_64.exe`} {
		helperExit := strings.NewReplacer("$DeniedImageJson", strings.ReplaceAll(image, `\`, `\\`), "$ProbeError", "5").
			Replace("application_file_not_writable/$DeniedImageJson:$ProbeError")
		line := strings.NewReplacer("$InstallPhase", "checking_destination", "$InstallOutcome", "failed",
			"$HelperExit", helperExit, "$UnpackReport", "").Replace(plain)
		var decoded map[string]string
		if err := json.Unmarshal([]byte(line), &decoded); err != nil {
			t.Fatalf("record for %q is not JSON: %v", image, err)
		}
		if decoded["helperExit"] != "application_file_not_writable/"+image+":5" {
			t.Fatalf("record for %q decoded as %v", image, decoded)
		}
	}

	integrity := functionBody(t, text, "InstallerIntegrity")
	if !strings.Contains(integrity, "advapi32::GetTokenInformation(p -4, i 25,") || !strings.Contains(integrity, "advapi32::GetSidSubAuthority(") {
		t.Fatal("InstallerIntegrity must read TokenIntegrityLevel of this process")
	}
	onInit := functionBody(t, text, ".onInit")
	call := strings.Index(onInit, "Call InstallerIntegrity")
	low := strings.Index(onInit, "${AndIf} $InstallerIntegrity < 8192")
	exit := strings.Index(onInit, `StrCpy $HelperExit "installer_low_integrity/$InstallerIntegrity"`)
	box := strings.Index(onInit, `MessageBox MB_ICONSTOP "$(CageSetupLowIntegrity)$\r$\n$(CageSetupLowIntegrityFix)" /SD IDOK`)
	quit := strings.Index(onInit[max(box, 0):], "Quit")
	directory := strings.Index(onInit, "Call SetDefaultInstallDirectory")
	if call < 0 || low < call || exit < low || box < exit || quit < 0 || directory < box {
		t.Fatal("a low-integrity installer must record and stop in .onInit before choosing a directory")
	}
	if !strings.Contains(onInit[low-60:low], `${If} $InstallerIntegrity != ""`) {
		t.Fatal("an unknown integrity level must not stop the installer")
	}

	languages, err := os.ReadFile("CageInstallerLanguages.nsh")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][2]string{
		"CageSetupWriteDenied":     {"安装失败，原因是", "Couldn't install: "},
		"CageUninstallWriteDenied": {"卸载失败，原因是", "Couldn't uninstall: "},
		"CageSetupWriteDeniedFix":  {"解决建议：", "Suggestion: "},
		"CageSetupLowIntegrity":    {"安装失败，原因是", "Couldn't install: "},
		"CageSetupLowIntegrityFix": {"解决建议：", "Suggestion: "},
	}
	seen := map[string]int{}
	for _, line := range strings.Split(string(languages), "\n") {
		for name, prefix := range want {
			for i, lang := range []string{"${LANG_SIMPCHINESE}", "${LANG_ENGLISH}"} {
				head := "LangString " + name + " " + lang + ` "`
				if rest, ok := strings.CutPrefix(line, head); ok {
					seen[name]++
					if !strings.HasPrefix(rest, prefix[i]) {
						t.Fatalf("%s does not start with %q: %s", name, prefix[i], line)
					}
					if strings.Contains(name, "WriteDenied") && !strings.HasSuffix(name, "Fix") &&
						(!strings.Contains(line, "$DeniedImage") || !strings.Contains(line, "$ProbeError")) {
						t.Fatalf("%s must name the image and the error code: %s", name, line)
					}
					if name == "CageSetupLowIntegrity" && !strings.Contains(line, "$InstallerIntegrity") {
						t.Fatalf("%s must show the integrity level: %s", name, line)
					}
				}
			}
		}
	}
	for name := range want {
		if seen[name] != 2 {
			t.Fatalf("%s needs exactly a Chinese and an English string, found %d", name, seen[name])
		}
	}
}

// orderOf fails unless every text occurs in body, each after the one before.
func orderOf(t *testing.T, body, what string, texts ...string) {
	t.Helper()
	at := 0
	for _, text := range texts {
		next := strings.Index(body[at:], text)
		if next < 0 {
			t.Fatalf("%s: %q is missing or out of order", what, text)
		}
		at += next + len(text)
	}
}

// An installation that was interrupted while it exchanged the program files
// used to stop every later installation, update and uninstallation at its
// record. Both programs repair it first and stop only when that fails, with
// the cause in the message; the record is never something the user handles.
func TestInterruptedInstallationIsRepairedFirst(t *testing.T) {
	source, err := os.ReadFile("Cage.nsi")
	if err != nil {
		t.Fatal(err)
	}
	text := string(source)
	install := sectionBody(t, text, `Section "Cage" Main`)
	orderOf(t, install, "installing", "-Operation heal ", "-Operation recover-rollback ",
		"!insertmacro CageTransactionPending $2", `StrCpy $SettleDirection "-Salvage"`, "Call SettleInstallation", "${If} $SettleExit != 0", `Abort "$(CageSetupDetail5)"`,
		"-Operation discard-stage ", "Call CheckDestination", "!insertmacro CreateCageStage", `FileWriteUTF16LE $1 "$StageDir"`,
		`File /r "${APP_DIR}\*"`, "-Operation prepare ", `Delete "$StageNote"`, "-Operation detach ")
	orderOf(t, install, "an update's record", `${If} $ExistingInstall == "1"`, `StrCpy $2 "-Deferred"`, "-KeepInPlace CageData $2 ")
	for step, abort := range map[string]string{"-Operation detach ": "CageSetupBusyFiles", "-Operation move ": "CageSetupDetail9", "-Operation attach ": "CageSetupRestore"} {
		orderOf(t, install, "going back after"+step, step, "Call FinishCancelledUpgrade", `Abort "$(`+abort+`)"`)
	}
	finish := functionBody(t, text, "FinishCancelledUpgrade")
	orderOf(t, finish, "going back", `StrCpy $SettleDirection "-Direction back"`, "Call SettleInstallation", "${If} $SettleExit != 0", `${OrIf} $SettleOutcome == "damaged"`, `/complete:$SettleExit"`, `Abort "$(CageSetupDetail2)"`)

	uninstall := sectionBody(t, text, `Section "Uninstall"`)
	orderOf(t, uninstall, "uninstalling", "!insertmacro CageTransactionPending $2", `StrCpy $SettleDirection "-Salvage"`, "Call un.SettleInstallation", "${If} $SettleExit != 0",
		`Abort "$(CageSetupDetail14)"`, "!insertmacro CheckUninstallTarget", "-Operation uninstall ", `${If} ${FileExists} "$INSTDIR.cage-stage.txt"`, "-Operation discard-stage ", `RMDir "$INSTDIR"`)
	if strings.Contains(uninstall, `Delete "$INSTDIR.cage-stage.txt"`) {
		t.Fatal("the uninstaller deletes the note of an unpacked folder without the folder")
	}
	orderOf(t, functionBody(t, text, "un.onInit"), "starting the uninstaller", "!insertmacro CageTransactionPending $2", "${If} $2 != 1", "!insertmacro CheckUninstallTarget")

	languages, err := os.ReadFile("CageInstallerLanguages.nsh")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(languages), "\n") {
		for _, word := range []string{"$TransactionRecord", ".cage-installation.json", "回执", "事务", "transaction"} {
			if strings.HasPrefix(line, "LangString ") && strings.Contains(line, word) {
				t.Fatalf("an installer message sends the user to the transaction record: %s", line)
			}
		}
	}
}

// Installing into another folder left the old one's PATH entry in front, and
// the old folder's uninstaller deleted the new installation's shortcuts and
// its entry in Windows' list of apps.
func TestMovedInstallationKeepsItsRegistration(t *testing.T) {
	source, err := os.ReadFile("Cage.nsi")
	if err != nil {
		t.Fatal(err)
	}
	text := string(source)
	orderOf(t, sectionBody(t, text, `Section "Cage" Main`), "installing into another folder",
		`ReadRegStr $PreviousLocation HKCU "${UNINSTALL_KEY}" "InstallLocation"`, `WriteRegStr HKCU "${UNINSTALL_KEY}" "InstallLocation" "$INSTDIR"`,
		`!insertmacro SameInstallFolder "$PreviousLocation" "$INSTDIR" $0`, `user-path remove "$PreviousLocation\resources"`, `user-path add "$INSTDIR\resources"`)
	orderOf(t, sectionBody(t, text, `Section "Uninstall"`), "uninstalling an older copy", "-Operation uninstall ",
		`ReadRegStr $0 HKCU "${UNINSTALL_KEY}" "InstallLocation"`, `!insertmacro SameInstallFolder "$0" "$INSTDIR" $1`, `${If} $0 == ""`, "${OrIf} $1 == 1",
		`Delete "$DESKTOP\Cage.lnk"`, `DeleteRegKey HKCU "${UNINSTALL_KEY}"`, "${EndIf}", `RMDir "$INSTDIR"`)
	if strings.Count(text, "DeleteRegKey") != 1 {
		t.Fatal("the registration is deleted in another place too")
	}
}
