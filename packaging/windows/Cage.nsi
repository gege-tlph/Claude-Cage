Unicode true
RequestExecutionLevel user
; Per-file decompression avoids a full payload copy in the system TEMP drive.
SetCompressor lzma
SetCompressorDictSize 32
ManifestDPIAware true
ManifestSupportedOS all

!include MUI2.nsh
!define MUI_ICON "Cage.ico"
!define MUI_UNICON "Cage.ico"
!include LogicLib.nsh
!include FileFunc.nsh
!include x64.nsh
!include WinVer.nsh
!include nsDialogs.nsh

!ifndef APP_DIR
  !error "APP_DIR is required"
!endif
!ifndef VERSION
  !error "VERSION is required"
!endif
!ifndef VERSION_NUMERIC
  !error "VERSION_NUMERIC is required"
!endif
!ifndef OUTPUT_FILE
  !error "OUTPUT_FILE is required"
!endif
; UPDATE_ONLY builds the update installer of a release
; (Cage-<version>-windows-amd64-update.exe): no payload of
; its own; it installs the folder the App patched from the installed one
; (/STAGE=, internal/appupdate/patch), after checking that folder against its
; embedded list (FILE_MANIFEST). Otherwise it is this installer, run only by
; the in-app update (/S /UPDATE).

!define APP_ID "io.github.lee-xeo.claude-cage"
!define UNINSTALL_KEY "Software\Microsoft\Windows\CurrentVersion\Uninstall\ClaudeCage"
!define WEBVIEW2_APP_ID "{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}"
; SHA-1 thumbprint of cage-lite-signing.cer, the release signing certificate.
!define PUBLISHER_THUMBPRINT "C907D4C6B1C3806D5BF839C232977ACD79A8C1D5"
Name "Cage lite ${VERSION}"
OutFile "${OUTPUT_FILE}"
InstallDir "$LOCALAPPDATA\Programs\Cage"
InstallDirRegKey HKCU "${UNINSTALL_KEY}" "InstallLocation"
VIProductVersion "${VERSION_NUMERIC}"
VIAddVersionKey /LANG=1033 "ProductName" "Cage lite"
VIAddVersionKey /LANG=1033 "ProductVersion" "${VERSION}"
VIAddVersionKey /LANG=1033 "FileVersion" "${VERSION}"
VIAddVersionKey /LANG=1033 "FileDescription" "Cage lite Windows Installer"
VIAddVersionKey /LANG=1033 "LegalCopyright" "Cage contributors"

!ifdef SIGN_SCRIPT
  !uninstfinalize '"${SIGN_PWSH}" -NoProfile -File "${SIGN_SCRIPT}" -Path "%1"' = 0
!endif

!define MUI_ABORTWARNING
!define MUI_LANGDLL_ALLLANGUAGES
!define MUI_LANGDLL_WINDOWTITLE "Cage lite"
!define MUI_LANGDLL_INFO "$(CageInstallerLanguage)"
!define MUI_FINISHPAGE_RUN "$INSTDIR\Cage.exe"
!define MUI_FINISHPAGE_RUN_NOTCHECKED
!define MUI_FINISHPAGE_TEXT "$(CageFinishHelp)"
!insertmacro MUI_PAGE_WELCOME
!insertmacro MUI_PAGE_LICENSE "${APP_DIR}/LICENSE.txt"
!define MUI_DIRECTORYPAGE_TEXT_TOP "$(CageDirectoryHelp)"
!define MUI_PAGE_CUSTOMFUNCTION_LEAVE DirectoryPageLeave
!insertmacro MUI_PAGE_DIRECTORY
Page custom ShortcutOptionsPage ShortcutOptionsLeave
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH
!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES
!include "CageInstallerOptions.nsh"
Var StageDir
Var StageError
Var BackupDir
Var ExistingInstall
Var DesktopShortcutControl
Var StartMenuShortcutsControl
Var TrustPublisherControl
Var TrustPublisher
Var PublisherChecked
Var InstallationMutex
Var TransactionRecord
; Names the folder being unpacked into until the transaction record does, so
; that the next installation can delete what an interrupted one left.
Var StageNote
; Where the App was registered before this installation.
Var PreviousLocation
Var UninstallManifest
Var InstallPhase
Var InstallOutcome
Var HelperExit
Var DiagnosticArguments
Var InstallerSystemLanguage
; ',"unpack":{...}' after a payload that did not unpack, else empty.
Var UnpackReport
Var UnpackInspected
Var BusyImage
; Windows PowerShell for the installation helper; see SelectWindowsPowerShell.
Var PowerShell
; JSON spelling of $BusyImage. Both only ever hold one of the fixed relative
; images in ProbeApplicationStopped, never a user-chosen path or process name.
Var BusyImageJson
; The same for an image that could not be opened for another reason than a
; sharing or lock violation, and the Win32 error of that probe (#488).
Var DeniedImage
Var DeniedImageJson
Var ProbeError
; This process's integrity level (RID, 8192 = Medium); see InstallerIntegrity.
Var InstallerIntegrity

!include "CageInstallerRecovery.nsh"
!include "CageInstallerLanguages.nsh"
!include "CageInstallerLanguageSelection.nsh"

!insertmacro CageSettleFunctions ""
!insertmacro CageSettleFunctions "un."

; The staged payload, before anything of the installation moved.
Function DiscardStage
  RMDir /r "$StageDir"
  ${IfNot} ${FileExists} "$StageDir\*.*"
    Delete "$StageNote"
  ${EndIf}
FunctionEnd

Function WriteInstallDiagnostic
  Push $2
  Push $3
  Push $4
  StrCpy $4 $DiagnosticFile
  ; /S and /UPDATE have no installer window. Without /DIAGNOSTICS=, still
  ; leave this same one-line record under TEMP. An interactive install stays
  ; quiet unless that option was passed.
  ${If} $4 == ""
  ${AndIf} ${Silent}
    StrCpy $4 "$TEMP\Cage-setup-diagnostics.json"
  ${EndIf}
  ${If} $4 != ""
    StrCpy $3 0
    IfErrors 0 +2
      StrCpy $3 1
    ClearErrors
    FileOpen $2 "$4" w
    ${IfNot} ${Errors}
      ; busyFile is added only while an application image is in use
      ; (upstream #1690), so every other record keeps its fields.
      ${If} $BusyImageJson != ""
        FileWrite $2 '{"phase":"$InstallPhase","status":"$InstallOutcome","helperExit":"$HelperExit"$UnpackReport,"busyFile":"$BusyImageJson"}$\r$\n'
      ${Else}
        FileWrite $2 '{"phase":"$InstallPhase","status":"$InstallOutcome","helperExit":"$HelperExit"$UnpackReport}$\r$\n'
      ${EndIf}
      FileClose $2
    ${EndIf}
    ${If} $3 == 1
      SetErrors
    ${Else}
      ClearErrors
    ${EndIf}
  ${EndIf}
  Pop $4
  Pop $3
  Pop $2
FunctionEnd

; The payload did not unpack into $StageDir (#488): with diagnostics, record
; the first short or missing file, files written of all and the free space
; (installation-files.ps1 inspect-stage, against the embedded manifest).
; Then the staged folder goes. File aborts the section by itself when it
; cannot write, so .onInstFailed calls this too; it runs once.
Function UnpackFailed
  ${If} $UnpackInspected == "1"
  ${OrIf} $StageDir == ""
    Return
  ${EndIf}
  StrCpy $UnpackInspected "1"
  Push $0
  Push $1
  Push $2
  Push $3
  ${If} $DiagnosticFile != ""
    ; On a full disk these may not fit either (a silent install skips the
    ; file); then there is no report, and the staged folder still goes.
    InitPluginsDir
    SetOutPath "$PLUGINSDIR"
    ClearErrors
    File /oname=installation-files.ps1 "installation-files.ps1"
    File /oname=install-files.json "${FILE_MANIFEST}"
    ${IfNot} ${Errors}
      SetOutPath "$TEMP"
      nsExec::ExecToStack '"$PowerShell" -NoProfile -ExecutionPolicy Bypass -File "$PLUGINSDIR\installation-files.ps1" -Operation inspect-stage -Target "$StageDir" -Manifest "$PLUGINSDIR\install-files.json"'
      Pop $0
      Pop $1
      StrCpy $2 $1 1
      StrCpy $3 $1 "" -1
      ${If} $0 == 0
      ${AndIf} $2 == "{"
      ${AndIf} $3 == "}"
        StrCpy $UnpackReport ',"unpack":$1'
      ${EndIf}
    ${EndIf}
  ${EndIf}
  SetOutPath "$TEMP"
  Call DiscardStage
  Pop $3
  Pop $2
  Pop $1
  Pop $0
FunctionEnd

!macro InstallPhase NAME
  StrCpy $InstallPhase "${NAME}"
  Call WriteInstallDiagnostic
!macroend

Function un.WriteInstallDiagnostic
  ${If} $DiagnosticFile != ""
    Push $2
    Push $3
    StrCpy $3 0
    IfErrors 0 +2
      StrCpy $3 1
    ClearErrors
    FileOpen $2 "$DiagnosticFile" w
    ${IfNot} ${Errors}
      ${If} $BusyImageJson != ""
        FileWrite $2 '{"phase":"$InstallPhase","status":"$InstallOutcome","helperExit":"$HelperExit","busyFile":"$BusyImageJson"}$\r$\n'
      ${Else}
        FileWrite $2 '{"phase":"$InstallPhase","status":"$InstallOutcome","helperExit":"$HelperExit"}$\r$\n'
      ${EndIf}
      FileClose $2
    ${EndIf}
    ${If} $3 == 1
      SetErrors
    ${Else}
      ClearErrors
    ${EndIf}
    Pop $3
    Pop $2
  ${EndIf}
FunctionEnd

!macro UninstallPhase NAME
  StrCpy $InstallPhase "${NAME}"
  Call un.WriteInstallDiagnostic
!macroend

Function un.onUninstFailed
  StrCpy $InstallOutcome "failed"
  Call un.WriteInstallDiagnostic
FunctionEnd

Function un.onUninstSuccess
  StrCpy $InstallOutcome "success"
  !insertmacro UninstallPhase "completed"
FunctionEnd

Function .onInstFailed
  ${If} $InstallPhase == "unpacking_application"
    Call UnpackFailed
  ${EndIf}
  StrCpy $InstallOutcome "failed"
  Call WriteInstallDiagnostic
  ; Nothing changes any more, but this window stays until it is closed, and a
  ; Cage opened meanwhile, as the message says, would find the lock.
  ${If} $InstallationMutex != ""
    System::Call 'kernel32::CloseHandle(p $InstallationMutex)'
    StrCpy $InstallationMutex ""
  ${EndIf}
FunctionEnd

Function .onInstSuccess
  StrCpy $InstallOutcome "success"
  Call WriteInstallDiagnostic
FunctionEnd

!macro AcquireInstallationMutex
  ; NSIS and UpdateInstaller both reject an existing named object and keep
  ; their handle until the transaction ends. No caller waits for ownership.
  System::Call 'kernel32::CreateMutexW(p 0, i 0, w "Global\Cage.Installation") p.r0 ?e'
  Pop $1
  ${If} $0 == 0
    SetErrorLevel 2
    Abort "$(CageSetupDetail0)"
  ${EndIf}
  StrCpy $InstallationMutex $0
  ${If} $1 == 183
    SetErrorLevel 2
    Abort "$(CageSetupDetail1)"
  ${EndIf}
!macroend

!macro SelectWindowsPowerShell
  ; This installer is a 32-bit program, so on 64-bit Windows $SYSDIR leads to
  ; the 32-bit PowerShell. Its CLR crashes on some machines before the helper
  ; runs, and installing reports that the installation could not be locked
  ; (#1292). Sysnative reaches the native PowerShell from a 32-bit process.
  StrCpy $PowerShell "$SYSDIR\WindowsPowerShell\v1.0\powershell.exe"
  ${If} ${RunningX64}
  ${AndIf} ${FileExists} "$WINDIR\Sysnative\WindowsPowerShell\v1.0\powershell.exe"
    StrCpy $PowerShell "$WINDIR\Sysnative\WindowsPowerShell\v1.0\powershell.exe"
  ${EndIf}
!macroend

!macro RequireFullLanguagePowerShell
  ; installation-files.ps1 needs .NET calls and Add-Type. A WDAC or AppLocker
  ; policy that locks PowerShell to ConstrainedLanguage stops it before it runs
  ; (upstream 0f11df9a, #1266).
  nsExec::ExecToStack '"$PowerShell" -NoProfile -NonInteractive -Command "$$ExecutionContext.SessionState.LanguageMode"'
  Pop $0
  Pop $1
  StrCpy $1 $1 12
  ${If} $0 == 0
  ${AndIf} $1 != "FullLanguage"
    StrCpy $HelperExit "powershell_constrained_language"
    SetErrorLevel 2
    ; The status line shows one line and cuts this text short.
    MessageBox MB_ICONSTOP "$(CageSetupPowerShellPolicy)" /SD IDOK
    Abort "$(CageSetupPowerShellPolicy)"
  ${EndIf}
!macroend

Function .onGUIEnd
  ${If} $InstallationMutex != ""
    System::Call 'kernel32::CloseHandle(p $InstallationMutex)'
  ${EndIf}
FunctionEnd

Function un.onGUIEnd
  ${If} $InstallationMutex != ""
    System::Call 'kernel32::CloseHandle(p $InstallationMutex)'
  ${EndIf}
FunctionEnd

Function LoadShortcutOptions
  ; Fresh installs enable both entries. Older installs inherit actual shortcuts.
  StrCpy $DesktopShortcut 1
  StrCpy $StartMenuShortcuts 1
  ReadRegStr $0 HKCU "${UNINSTALL_KEY}" "InstallLocation"
  ${If} $0 != ""
    StrCpy $DesktopShortcut 0
    StrCpy $StartMenuShortcuts 0
    ${If} ${FileExists} "$DESKTOP\Cage.lnk"
      StrCpy $DesktopShortcut 1
    ${EndIf}
    ${If} ${FileExists} "$SMPROGRAMS\Cage\Cage.lnk"
      StrCpy $StartMenuShortcuts 1
    ${EndIf}
  ${EndIf}
  ClearErrors
  ReadRegDWORD $0 HKCU "${UNINSTALL_KEY}" "DesktopShortcut"
  ${IfNot} ${Errors}
    StrCpy $DesktopShortcut $0
  ${EndIf}
  ClearErrors
  ReadRegDWORD $0 HKCU "${UNINSTALL_KEY}" "StartMenuShortcuts"
  ${IfNot} ${Errors}
    StrCpy $StartMenuShortcuts $0
  ${EndIf}
FunctionEnd

Function ShortcutOptionsPage
  !insertmacro MUI_HEADER_TEXT "$(CageShortcutsTitle)" "$(CageShortcutsHelp)"
  nsDialogs::Create 1018
  Pop $0
  ${If} $0 == error
    Abort
  ${EndIf}
  nsDialogs::SetRTL $(^RTL)
  ${NSD_CreateCheckbox} 0 8u 100% 16u "$(CageDesktopShortcut)"
  Pop $DesktopShortcutControl
  ${NSD_SetState} $DesktopShortcutControl $DesktopShortcut
  ${NSD_CreateCheckbox} 0 36u 100% 16u "$(CageStartMenuShortcuts)"
  Pop $StartMenuShortcutsControl
  ${NSD_SetState} $StartMenuShortcutsControl $StartMenuShortcuts
  ; Offered once Windows is found not to trust the publisher yet: in-app
  ; updates are accepted only from a trusted signature.
  ${If} $PublisherChecked != 1
    StrCpy $PublisherChecked 1
    Call PublisherTrusted
    ${If} $0 != 1
      StrCpy $TrustPublisher 1
    ${EndIf}
  ${EndIf}
  StrCpy $TrustPublisherControl ""
  ${If} $TrustPublisher != ""
    ${NSD_CreateCheckbox} 0 64u 100% 16u "$(CageTrustPublisher)"
    Pop $TrustPublisherControl
    ${NSD_SetState} $TrustPublisherControl $TrustPublisher
  ${EndIf}
  ${NSD_OnBack} ShortcutOptionsLeave
  nsDialogs::Show
FunctionEnd

Function ShortcutOptionsLeave
  ${NSD_GetState} $DesktopShortcutControl $DesktopShortcut
  ${NSD_GetState} $StartMenuShortcutsControl $StartMenuShortcuts
  ${If} $TrustPublisherControl != ""
    ${NSD_GetState} $TrustPublisherControl $TrustPublisher
  ${EndIf}
FunctionEnd

; Sets $0 to 1 when the user or the machine trusts the release publisher.
Function PublisherTrusted
  nsExec::ExecToStack '"$PowerShell" -NoProfile -NonInteractive -Command "if ((Test-Path Cert:\CurrentUser\Root\${PUBLISHER_THUMBPRINT}) -or (Test-Path Cert:\LocalMachine\Root\${PUBLISHER_THUMBPRINT})) { exit 0 } else { exit 3 }"'
  Pop $0
  Pop $1
  ${If} $0 == 0
    StrCpy $0 1
  ${Else}
    StrCpy $0 0
  ${EndIf}
FunctionEnd

!include "CageInstallerDirectory.nsh"

Function SetDefaultInstallDirectory
  ${If} $CageInstallDirectory != ""
    StrCpy $INSTDIR $CageInstallDirectory
    Return
  ${EndIf}
  ; Keep upgrades in the registered location, including installations on C:.
  ReadRegStr $0 HKCU "${UNINSTALL_KEY}" "InstallLocation"
  ${If} $0 != ""
    StrCpy $INSTDIR $0
    Return
  ${EndIf}
  System::Call 'kernel32::GetDriveTypeW(w "D:\") i .r0'
  ${If} $0 == 3
    ; D:\ is preferred only when its root lets us create the stage folder,
    ; and another program's D:\Cage keeps the per-user default.
    StrCpy $2 $INSTDIR
    !insertmacro PreferWritableInstallParent "D:\" "D:\Cage"
    ${If} $INSTDIR == "D:\Cage"
      Call ClassifyDestination
      ${If} $0 == "foreign"
        StrCpy $INSTDIR $2
      ${EndIf}
    ${EndIf}
  ${EndIf}
FunctionEnd

; Records the first busy image in $BusyImage, or the first image that cannot
; be opened for another reason in $DeniedImage, with the Win32 error of the
; probe in $ProbeError, and leaves the decision to the caller.
!macro ProbeStopped FILE
  ${If} $BusyImage == ""
  ${AndIf} $DeniedImage == ""
  ${AndIf} ${FileExists} "$INSTDIR\${FILE}"
    ; Exclusive write access also detects images whose VM/controller has no window.
    ; Process exit can precede release of its executable's sharing lock.
    ; Retry sharing/lock violations briefly; never replace an image still in use.
    Push $1
    Push $2
    StrCpy $1 0
    ${Do}
      System::Call 'kernel32::CreateFileW(w "$INSTDIR\${FILE}", i 0x40000000, i 0, p 0, i 3, i 0, p 0) p .r0 ?e'
      Pop $2
      ${If} $0 != -1
        ${ExitDo}
      ${EndIf}
      ${If} $2 != 32
      ${AndIf} $2 != 33
        ${ExitDo}
      ${EndIf}
      IntOp $1 $1 + 1
      ${If} $1 >= 30
        ${ExitDo}
      ${EndIf}
      Sleep 100
    ${Loop}
    StrCpy $ProbeError $2
    Pop $2
    Pop $1
    ${If} $0 == -1
      ; Only 32 (sharing violation) and 33 (lock violation) mean that another
      ; program holds the image. Access denied (5) comes from the file's
      ; permissions, its read-only attribute, security software or an
      ; installer running at low integrity, and is reported as such (#488).
      ${If} $ProbeError == 32
      ${OrIf} $ProbeError == 33
        ; Only the known relative image is reported. A failed exclusive open
        ; does not identify which process holds it, so none is named.
        StrCpy $BusyImage "${FILE}"
        ; JSON needs each Windows separator escaped; the fixed names contain no
        ; quotes or control characters.
        !searchreplace CAGE_BUSY_IMAGE_JSON "${FILE}" "\" "\\"
        StrCpy $BusyImageJson "${CAGE_BUSY_IMAGE_JSON}"
        !undef CAGE_BUSY_IMAGE_JSON
      ${Else}
        StrCpy $DeniedImage "${FILE}"
        !searchreplace CAGE_DENIED_IMAGE_JSON "${FILE}" "\" "\\"
        StrCpy $DeniedImageJson "${CAGE_DENIED_IMAGE_JSON}"
        !undef CAGE_DENIED_IMAGE_JSON
      ${EndIf}
    ${Else}
      System::Call 'kernel32::CloseHandle(p r0)'
    ${EndIf}
  ${EndIf}
!macroend

!macro CheckStopped FILE
  StrCpy $BusyImage ""
  StrCpy $BusyImageJson ""
  StrCpy $DeniedImage ""
  StrCpy $DeniedImageJson ""
  !insertmacro ProbeStopped "${FILE}"
  ${If} $BusyImage != ""
    StrCpy $HelperExit "application_file_in_use"
!ifdef __UNINSTALL__
    ; un.onInit has no failure callback after Abort; record the busy file here.
    StrCpy $InstallOutcome "failed"
    Call un.WriteInstallDiagnostic
!endif
    SetErrorLevel 2
    Abort "$(CageSetupStop)"
  ${ElseIf} $DeniedImage != ""
    StrCpy $HelperExit "application_file_not_writable/$DeniedImageJson:$ProbeError"
!ifdef __UNINSTALL__
    StrCpy $InstallOutcome "failed"
    Call un.WriteInstallDiagnostic
    MessageBox MB_ICONSTOP "$(CageUninstallWriteDenied)$\r$\n$(CageSetupWriteDeniedFix)" /SD IDOK
    SetErrorLevel 2
    Abort "$(CageUninstallWriteDenied)"
!else
    ; The status line shows one line; the message box shows both.
    MessageBox MB_ICONSTOP "$(CageSetupWriteDenied)$\r$\n$(CageSetupWriteDeniedFix)" /SD IDOK
    SetErrorLevel 2
    Abort "$(CageSetupWriteDenied)"
!endif
  ${EndIf}
!macroend

!macro ProbeApplicationStopped
  StrCpy $BusyImage ""
  StrCpy $BusyImageJson ""
  StrCpy $DeniedImage ""
  StrCpy $DeniedImageJson ""
  !insertmacro ProbeStopped "Cage.exe"
  !insertmacro ProbeStopped "resources\cage.exe"
  !insertmacro ProbeStopped "resources\mihomo.exe"
  !insertmacro ProbeStopped "resources\runtime\qemu\qemu-system-x86_64.exe"
  !insertmacro ProbeStopped "resources\runtime\python\python.exe"
!macroend

; Sets $InstallerIntegrity to the RID of this process's integrity level
; (4096 Low, 8192 Medium, 12288 High), or "" when Windows reports none.
; A process runs at the lower of the user's level and the level its file is
; labelled with: an installer written into a Low-labelled download folder and
; then moved out keeps the label, runs at Low, and every write to the user's
; folders fails with error 5 (#488).
Function InstallerIntegrity
  Push $0
  Push $1
  Push $2
  Push $3
  Push $4
  Push $5
  StrCpy $InstallerIntegrity ""
  ; -4 is GetCurrentProcessToken(); 25 is TokenIntegrityLevel.
  System::Call 'advapi32::GetTokenInformation(p -4, i 25, p 0, i 0, *i .r1) i .r0'
  ${If} $1 > 0
    System::Alloc $1
    Pop $2
    System::Call 'advapi32::GetTokenInformation(p -4, i 25, p r2, i r1, *i .r1) i .r0'
    ${If} $0 != 0
      ; TOKEN_MANDATORY_LABEL starts with the label SID (S-1-16-<RID>).
      System::Call '*$2(p .r3)'
      System::Call 'advapi32::GetSidSubAuthorityCount(p r3) p .r4'
      System::Call '*$4(&i1 .r5)'
      ${If} $5 > 0
        IntOp $5 $5 - 1
        System::Call 'advapi32::GetSidSubAuthority(p r3, i r5) p .r4'
        System::Call '*$4(i .r5)'
        StrCpy $InstallerIntegrity $5
      ${EndIf}
    ${EndIf}
    System::Free $2
  ${EndIf}
  Pop $5
  Pop $4
  Pop $3
  Pop $2
  Pop $1
  Pop $0
FunctionEnd

Function .onInit
  !insertmacro CageSelectInstallerLanguage
  !insertmacro SelectWindowsPowerShell
  StrCpy $InstallerSystemLanguage $LANGUAGE
  StrCpy $InstallOutcome "running"
  StrCpy $HelperExit ""
  SetShellVarContext current
  SetRegView 64
  Call LoadShortcutOptions
  Call ParseCageInstallOptions
  ${If} $CageOptionError != ""
    StrCpy $InstallPhase "parsing_arguments"
    StrCpy $InstallOutcome "failed"
    StrCpy $HelperExit "invalid_installer_arguments"
    Call WriteInstallDiagnostic
    MessageBox MB_ICONSTOP "$CageOptionError" /SD IDOK
    SetErrorLevel 2
    Quit
  ${EndIf}
!ifdef UPDATE_ONLY
  ${If} $UpdateMode != "1"
  ${OrIf} $PatchStage == ""
  ${OrIfNot} ${FileExists} "$PatchStage\Cage.install-id"
    StrCpy $InstallPhase "parsing_arguments"
    StrCpy $InstallOutcome "failed"
    StrCpy $HelperExit "update_stage_missing"
    Call WriteInstallDiagnostic
    MessageBox MB_ICONSTOP "This installer only installs a Cage lite update the app prepared. Use the full installer instead." /SD IDOK
    SetErrorLevel 2
    Quit
  ${EndIf}
!endif
  StrCpy $DiagnosticArguments ""
  ${If} $DiagnosticFile != ""
    StrCpy $DiagnosticArguments '-Diagnostics "$DiagnosticFile.helper.json"'
  ${EndIf}
  !insertmacro InstallPhase "initializing"
  ${IfNot} ${IsNativeAMD64}
    MessageBox MB_ICONSTOP "$(CageSetupArch)" /SD IDOK
    SetErrorLevel 1633
    Quit
  ${EndIf}
  ReadRegStr $0 HKLM "SOFTWARE\Microsoft\Windows NT\CurrentVersion" "CurrentBuildNumber"
  ReadRegStr $1 HKLM "SOFTWARE\Microsoft\Windows NT\CurrentVersion" "EditionID"
  ; Keep in step with host.WindowsBuildSupported: build 19044 only for the
  ; still-serviced Enterprise and IoT Enterprise LTSC 2021.
  StrCpy $2 ""
  ${If} $0 >= 19045
    StrCpy $2 "supported"
  ${ElseIf} $0 == 19044
    ${If} $1 == "EnterpriseS"
    ${OrIf} $1 == "EnterpriseSN"
    ${OrIf} $1 == "IoTEnterpriseS"
      StrCpy $2 "supported"
    ${EndIf}
  ${EndIf}
  ${If} $2 != "supported"
    MessageBox MB_ICONSTOP "$(CageSetupWindows)" /SD IDOK
    SetErrorLevel 1633
    Quit
  ${EndIf}
  ; Below Medium nothing in the user's profile can be written; stop before the
  ; probes and the staging folder report that as a busy file or a folder
  ; permission.
  Call InstallerIntegrity
  ${If} $InstallerIntegrity != ""
  ${AndIf} $InstallerIntegrity < 8192
    StrCpy $InstallPhase "checking_installer_integrity"
    StrCpy $InstallOutcome "failed"
    StrCpy $HelperExit "installer_low_integrity/$InstallerIntegrity"
    Call WriteInstallDiagnostic
    MessageBox MB_ICONSTOP "$(CageSetupLowIntegrity)$\r$\n$(CageSetupLowIntegrityFix)" /SD IDOK
    SetErrorLevel 2
    Quit
  ${EndIf}
  Call SetDefaultInstallDirectory
  !insertmacro MUI_LANGDLL_DISPLAY
FunctionEnd

; Sets $0 to root, fresh, existing or foreign for $INSTDIR.
Function ClassifyDestination
  Push $1
  Push $2
  ${GetRoot} "$INSTDIR" $0
  ${If} $0 == ""
  ${OrIf} $INSTDIR == $0
  ${OrIf} $INSTDIR == "$0\"
    StrCpy $0 "root"
    Goto classified
  ${EndIf}
  ${If} ${FileExists} "$INSTDIR\Cage.install-id"
    StrCpy $2 ""
    ClearErrors
    FileOpen $1 "$INSTDIR\Cage.install-id" r
    ${IfNot} ${Errors}
      FileRead $1 $2
      FileClose $1
    ${EndIf}
    StrCpy $0 "foreign"
    ${If} $2 == "${APP_ID}"
      StrCpy $0 "existing"
    ${EndIf}
    Goto classified
  ${EndIf}
  ; IfFileExists with a wildcard also matches an empty directory.
  ${DirState} "$INSTDIR" $0
  ${If} $0 == -1
  ${AndIf} ${FileExists} "$INSTDIR"
    StrCpy $0 "foreign"
    Goto classified
  ${EndIf}
  ${If} $0 != 1
    StrCpy $0 "fresh"
    Goto classified
  ${EndIf}
  ; A Cage folder loses its identity file when it is cleaned by hand,
  ; for example after deleting a VM, while CageData or other entries stay.
  ; It takes the update path: CageData stays in place and every file the
  ; manifest does not prove to be an old program file moves into the new
  ; installation instead of being deleted.
  StrCpy $0 "existing"
  ReadRegStr $1 HKCU "${UNINSTALL_KEY}" "InstallLocation"
  ${If} $1 != ""
    ${If} $1 == $INSTDIR
    ${OrIf} $1 == "$INSTDIR\"
      Goto classified
    ${EndIf}
  ${EndIf}
  ${If} ${FileExists} "$INSTDIR\CageData\*.*"
  ${OrIf} ${FileExists} "$INSTDIR\Cage-preserved-files\*.*"
  ${OrIf} ${FileExists} "$INSTDIR\Cage.install-files.json"
    Goto classified
  ${EndIf}
  ${If} ${FileExists} "$INSTDIR\Cage.exe"
  ${AndIf} ${FileExists} "$INSTDIR\resources\cage.exe"
    Goto classified
  ${EndIf}
  StrCpy $0 "foreign"
  classified:
  Pop $2
  Pop $1
FunctionEnd

; Interactive installs reject an unusable folder while it can still be changed.
Function DirectoryPageLeave
  Call ClassifyDestination
  ${If} $0 == "root"
    MessageBox MB_ICONEXCLAMATION|MB_OK "$(CageSetupDedicated)"
    Abort
  ${ElseIf} $0 == "foreign"
    MessageBox MB_ICONEXCLAMATION|MB_OK "$(CageSetupOtherFiles)"
    Abort
  ${EndIf}
FunctionEnd

Function CheckDestination
  Call ClassifyDestination
  ${If} $0 == "root"
    SetErrorLevel 2
    Abort "$(CageSetupDedicated)"
  ${ElseIf} $0 == "foreign"
    SetErrorLevel 2
    Abort "$(CageSetupOtherFiles)"
  ${EndIf}
  StrCpy $ExistingInstall "0"
  ${If} $0 == "existing"
    StrCpy $ExistingInstall "1"
    ; Never stop processes by their name or force-close user workloads.
    !insertmacro CheckStopped "Cage.exe"
    !insertmacro CheckStopped "resources\cage.exe"
    !insertmacro CheckStopped "resources\mihomo.exe"
    !insertmacro CheckStopped "resources\runtime\qemu\qemu-system-x86_64.exe"
    !insertmacro CheckStopped "resources\runtime\python\python.exe"
    ; A reused folder gets its identity back before the transaction, so a
    ; rollback restores an ordinary installation and finishes its receipt.
    ${IfNot} ${FileExists} "$INSTDIR\Cage.install-id"
      ClearErrors
      FileOpen $1 "$INSTDIR\Cage.install-id" w
      ${If} ${Errors}
        SetErrorLevel 2
        Abort "$(CageSetupUnpack)"
      ${EndIf}
      FileWrite $1 "${APP_ID}"
      FileClose $1
    ${EndIf}
  ${EndIf}
  ClearErrors
FunctionEnd

; Puts the previous installation back and discards the staged payload, however
; far this run came (installation-files.ps1, settle). Both exit codes and the
; first failure's diagnostic stay when that fails too; Cage.exe, which is in
; the installation folder all the time, then tries again at its next start.
Function FinishCancelledUpgrade
  StrCpy $2 $DiagnosticArguments
  ${If} $DiagnosticFile != ""
    StrCpy $DiagnosticArguments '-Diagnostics "$DiagnosticFile.complete.json"'
  ${EndIf}
  StrCpy $SettleDirection "-Direction back"
  Call SettleInstallation
  StrCpy $DiagnosticArguments $2
  ${If} $SettleExit != 0
  ${OrIf} $SettleOutcome == "damaged"
    StrCpy $HelperExit "$HelperExit/complete:$SettleExit"
    !insertmacro InstallPhase "completing_cancelled_upgrade"
    ${If} $SettleOutcome != "damaged"
      StrCpy $SettleAdvice "$(CageSetupDetail2Fix)"
    ${EndIf}
    MessageBox MB_ICONSTOP "$(CageSetupDetail2)$\r$\n$SettleAdvice" /SD IDOK
    SetErrorLevel 2
    Abort "$(CageSetupDetail2)"
  ${EndIf}
FunctionEnd

; A program of the new version is gone, which is what the exit code 3 of
; installation-files.ps1 says: the previous version comes back.
Function StopWithoutPrograms
  Call FinishCancelledUpgrade
  MessageBox MB_ICONSTOP "$(CageSetupMissing)$\r$\n$(CageSetupMissingFix)" /SD IDOK
  SetErrorLevel 2
  Abort "$(CageSetupMissing)"
FunctionEnd

Section "Cage" Main
  !insertmacro InstallPhase "acquiring_installation_lock"
  !insertmacro AcquireInstallationMutex
  !insertmacro InstallPhase "checking_powershell_language"
  !insertmacro RequireFullLanguagePowerShell
  StrCpy $TransactionRecord "$INSTDIR.cage-installation.json"
  StrCpy $StageNote "$INSTDIR.cage-stage.txt"
  !insertmacro CageTransactionPending $2
  ${If} $2 == 1
  ${OrIf} ${FileExists} "$StageNote"
    InitPluginsDir
    SetOutPath "$PLUGINSDIR"
    File /oname=installation-files.ps1 "installation-files.ps1"
    File /oname=verified-file-deletion.cs "verified-file-deletion.cs"
    SetOutPath "$TEMP"
  ${EndIf}
  ${If} ${FileExists} "$TransactionRecord"
    ; An in-app update rollback that moved nothing leaves a receipt that would
    ; stop every later installation; the helper archives only such a receipt.
    !insertmacro InstallPhase "healing_transaction_record"
    nsExec::ExecToStack '"$PowerShell" -NoProfile -ExecutionPolicy Bypass -File "$PLUGINSDIR\installation-files.ps1" -Operation heal -Target "$INSTDIR" -Receipt "$TransactionRecord" $DiagnosticArguments'
    Pop $0
    Pop $1
    StrCpy $HelperExit $0
    Call WriteInstallDiagnostic
    DetailPrint "$1"
  ${EndIf}
  ${If} ${FileExists} "$TransactionRecord"
    ; An installer whose rollback finished but whose receipt stayed (#1208,
    ; upstream 1789a9ed): the old program matches the receipt and the stage
    ; and backup are gone. The helper verifies that and archives the receipt.
    !insertmacro InstallPhase "recovering_previous_installation"
    nsExec::ExecToStack '"$PowerShell" -NoProfile -ExecutionPolicy Bypass -File "$PLUGINSDIR\installation-files.ps1" -Operation recover-rollback -Target "$INSTDIR" $DiagnosticArguments'
    Pop $0
    Pop $1
    StrCpy $HelperExit $0
    Call WriteInstallDiagnostic
    DetailPrint "$1"
  ${EndIf}
  !insertmacro CageTransactionPending $2
  ${If} $2 == 1
    ; Any other interrupted installation is completed or undone here.
    !insertmacro InstallPhase "recovering_previous_installation"
    StrCpy $SettleDirection "-Salvage"
    Call SettleInstallation
    StrCpy $HelperExit "$SettleExit/settle_$SettleOutcome:$SettleCode"
    Call WriteInstallDiagnostic
    ${If} $SettleExit != 0
      MessageBox MB_ICONSTOP "$(CageSetupDetail5)$\r$\n$SettleAdvice" /SD IDOK
      SetErrorLevel 2
      Abort "$(CageSetupDetail5)"
    ${EndIf}
  ${EndIf}
  ${If} ${FileExists} "$StageNote"
    ; An installation that stopped while it unpacked left its folder.
    nsExec::ExecToStack '"$PowerShell" -NoProfile -ExecutionPolicy Bypass -File "$PLUGINSDIR\installation-files.ps1" -Operation discard-stage -Target "$INSTDIR" -Source "$StageNote"'
    Pop $0
    Pop $1
    DetailPrint "$1"
    Delete "$StageNote"
  ${EndIf}
  !insertmacro InstallPhase "checking_destination"
  Call CheckDestination
  ${GetParent} "$INSTDIR" $0
  !insertmacro InstallPhase "creating_staging_directory"
  CreateDirectory "$0\"
  !insertmacro CreateCageStage "$0\" $StageDir
  ${If} $StageDir == ""
    ; The Win32 step and error code tell a blocked installer from a folder
    ; that is read-only (issue #1646): "gettempfilename:5".
    StrCpy $HelperExit "cannot_create_staging_directory/$StageError"
    DetailPrint "creating_staging_directory: $StageError"
    SetErrorLevel 2
    Abort "$(CageSetupStage)"
  ${EndIf}
  ClearErrors
  FileOpen $1 "$StageNote" w
  ${IfNot} ${Errors}
    FileWriteUTF16LE $1 "$StageDir"
    FileClose $1
  ${EndIf}
!ifdef UPDATE_ONLY
  ; The patched folder is copied in and checked against this installer's
  ; list before anything moves; it may lie on another drive than $INSTDIR.
  !insertmacro InstallPhase "copying_patched_application"
  ClearErrors
  CopyFiles /SILENT "$PatchStage\*.*" "$StageDir"
  ${If} ${Errors}
    Call UnpackFailed
    SetErrorLevel 2
    Abort "$(CageSetupUnpack)"
  ${EndIf}
  !insertmacro InstallPhase "verifying_patched_application"
  InitPluginsDir
  SetOutPath "$PLUGINSDIR"
  File /oname=installation-files.ps1 "installation-files.ps1"
  File /oname=install-files.json "${FILE_MANIFEST}"
  SetOutPath "$TEMP"
  nsExec::ExecToStack '"$PowerShell" -NoProfile -ExecutionPolicy Bypass -File "$PLUGINSDIR\installation-files.ps1" -Operation verify-stage -Target "$StageDir" -Manifest "$PLUGINSDIR\install-files.json" $DiagnosticArguments'
  Pop $0
  Pop $1
  StrCpy $HelperExit $0
  Call WriteInstallDiagnostic
  ${If} $0 != 0
    DetailPrint "$1"
    Call DiscardStage
    SetErrorLevel 2
    Abort "$(CageSetupUnpack)"
  ${EndIf}
  SetOutPath "$StageDir"
  ClearErrors
!else
  ClearErrors
  SetOutPath "$StageDir"
  ${If} ${Errors}
    Call DiscardStage
    StrCpy $HelperExit "cannot_enter_staging_directory"
    ; The staging folder exists; only entering it failed.
    StrCpy $StageError "setoutpath"
    SetErrorLevel 2
    Abort "$(CageSetupStage)"
  ${EndIf}
  ; File returns EXEC_ERROR when it cannot create or decompress a payload
  ; file, and the section stops before the next instruction. A check after
  ; File /r never runs for that abort, which is why the record stayed on
  ; unpacking_application with an empty helperExit (#488). Mark the step
  ; first so .onInstFailed can write it. WriteUninstaller only sets the
  ; error flag and continues, so its check is separate and does run.
  StrCpy $HelperExit "unpack_files"
  !insertmacro InstallPhase "unpacking_application"
!ifdef NSIS_WIN32_MAKENSIS
  File /r "${APP_DIR}\*"
!else
  File /r "${APP_DIR}/*"
!endif
!endif
  ; A File failure that only set the error flag (one that aborts the section
  ; reaches .onInstFailed instead) is reported the same way (#488).
  ${If} ${Errors}
    Call UnpackFailed
    SetErrorLevel 2
    Abort "$(CageSetupUnpack)"
  ${EndIf}
  StrCpy $HelperExit "write_uninstaller"
  !insertmacro InstallPhase "writing_uninstaller"
  WriteUninstaller "$StageDir\Uninstall.exe"
  ${If} ${Errors}
    Call UnpackFailed
    SetErrorLevel 2
    Abort "$(CageSetupUnpack)"
  ${EndIf}
  StrCpy $HelperExit ""

  ; Install the bundled offline runtime only when WebView2 is absent.
  !insertmacro InstallPhase "detecting_webview_runtime"
  SetRegView 32
  ReadRegStr $0 HKLM "SOFTWARE\Microsoft\EdgeUpdate\Clients\${WEBVIEW2_APP_ID}" "pv"
  ReadRegStr $1 HKCU "Software\Microsoft\EdgeUpdate\Clients\${WEBVIEW2_APP_ID}" "pv"
  SetRegView 64
  ${If} $0 == ""
  ${OrIf} $0 == "0.0.0.0"
    ${If} $1 == ""
    ${OrIf} $1 == "0.0.0.0"
      DetailPrint "$(CageSetupWebView)"
      !insertmacro InstallPhase "installing_webview_runtime"
      ExecWait '"$StageDir\resources\runtime\MicrosoftEdgeWebView2RuntimeInstallerX64.exe" /silent /install' $0
      StrCpy $HelperExit $0
      Call WriteInstallDiagnostic
      ${If} $0 != 0
        SetOutPath "$TEMP"
        Call DiscardStage
        SetErrorLevel 2
        Abort "$(CageSetupWebViewError)"
      ${EndIf}
    ${EndIf}
  ${EndIf}

  SetOutPath "$TEMP"
  StrCpy $BackupDir ""
  ${If} $ExistingInstall == "1"
    ${GetParent} "$INSTDIR" $0
    GetTempFileName $BackupDir "$0"
    Delete "$BackupDir"
  ${EndIf}
  InitPluginsDir
  SetOutPath "$PLUGINSDIR"
  File /oname=installation-files.ps1 "installation-files.ps1"
  File /oname=verified-file-deletion.cs "verified-file-deletion.cs"
  ; PowerShell 5.1 Add-Type must not resolve NSIS's native System.dll as a
  ; managed compiler reference from the plugin working directory.
  SetOutPath "$TEMP"
  ; The in-app update closed the App before starting this installer. A Cage
  ; window opened from the folder since then runs the previous version and
  ; keeps the updated one from confirming, so the update is rolled back
  ; (customer report, 0.2.2). Close that window process only; its controller
  ; and VM stay. A failure leaves the transaction as it was before 0.2.3.
  ${If} $UpdateMode == "1"
  ${AndIf} $ExistingInstall == "1"
    !insertmacro InstallPhase "closing_reopened_application"
    nsExec::ExecToStack '"$PowerShell" -NoProfile -ExecutionPolicy Bypass -File "$PLUGINSDIR\installation-files.ps1" -Operation close-app -Target "$INSTDIR"'
    Pop $0
    Pop $1
    DetailPrint "$1"
  ${EndIf}
  DetailPrint "$(CageSetupDetail6)"
  !insertmacro InstallPhase "preparing_file_transaction"
  ; Until something moves, the record of an update has a name that versions up
  ; to 0.3.4 do not stop at: they cannot repair a transaction by themselves.
  StrCpy $2 ""
  ${If} $ExistingInstall == "1"
    StrCpy $2 "-Deferred"
  ${EndIf}
  ; CageData is the default storage of a packaged Windows installation. It
  ; stays in place: a VM registered on it keeps its paths and open handles.
  nsExec::ExecToStack '"$PowerShell" -NoProfile -ExecutionPolicy Bypass -File "$PLUGINSDIR\installation-files.ps1" -Operation prepare -Target "$StageDir" -Source "$INSTDIR" -Backup "$BackupDir" -Receipt "$TransactionRecord" -KeepInPlace CageData $2 $DiagnosticArguments'
  Pop $0
  Pop $1
  StrCpy $HelperExit $0
  Call WriteInstallDiagnostic
  DetailPrint "$1"
  ${If} $0 == 3
    Call DiscardStage
    Call StopWithoutPrograms
  ${EndIf}
  ${If} $0 != 0
    Call DiscardStage
    SetErrorLevel 2
    Abort "$(CageSetupDetail7)"
  ${EndIf}
  ; The record names the staged folder from here on.
  Delete "$StageNote"
  ${If} $ExistingInstall == "1"
    ; Cage can be opened again while the payload unpacks. Windows lets detach
    ; rename a running image, so the old App and controller would keep running
    ; from the backup folder and the new App would attach to that controller.
    !insertmacro InstallPhase "rechecking_running_application"
    !insertmacro ProbeApplicationStopped
    ${If} $BusyImage != ""
      StrCpy $HelperExit "application_file_in_use"
      Call WriteInstallDiagnostic
      Call FinishCancelledUpgrade
      SetErrorLevel 2
      Abort "$(CageSetupStop)"
    ${EndIf}
    ${If} $DeniedImage != ""
      StrCpy $HelperExit "application_file_not_writable/$DeniedImageJson:$ProbeError"
      Call WriteInstallDiagnostic
      Call FinishCancelledUpgrade
      MessageBox MB_ICONSTOP "$(CageSetupWriteDenied)$\r$\n$(CageSetupWriteDeniedFix)" /SD IDOK
      SetErrorLevel 2
      Abort "$(CageSetupWriteDenied)"
    ${EndIf}
    !insertmacro InstallPhase "moving_previous_application"
    ; The installation folder itself stays; only its program and personal
    ; entries move, so kept data and open handles below it are untouched.
    ; The new Cage.exe takes the place of the old one first, in one step: a
    ; shortcut always finds one, and the new one repairs an interruption.
    nsExec::ExecToStack '"$PowerShell" -NoProfile -ExecutionPolicy Bypass -File "$PLUGINSDIR\installation-files.ps1" -Operation detach -Target "$BackupDir" -Source "$INSTDIR" -Receipt "$TransactionRecord" $DiagnosticArguments'
    Pop $0
    Pop $1
    StrCpy $HelperExit $0
    Call WriteInstallDiagnostic
    ${If} $0 == 3
      DetailPrint "$1"
      Call StopWithoutPrograms
    ${EndIf}
    ${If} $0 != 0
      DetailPrint "$1"
      Call FinishCancelledUpgrade
      SetErrorLevel 2
      Abort "$(CageSetupBusyFiles)"
    ${EndIf}
    DetailPrint "$(CageSetupDetail8)"
    !insertmacro InstallPhase "moving_personal_files"
    nsExec::ExecToStack '"$PowerShell" -NoProfile -ExecutionPolicy Bypass -File "$PLUGINSDIR\installation-files.ps1" -Operation move -Target "$StageDir" -Source "$BackupDir" -Receipt "$TransactionRecord" $DiagnosticArguments'
    Pop $0
    Pop $1
    StrCpy $HelperExit $0
    Call WriteInstallDiagnostic
    DetailPrint "$1"
    ${If} $0 != 0
      Call FinishCancelledUpgrade
      SetErrorLevel 2
      Abort "$(CageSetupDetail9)"
    ${EndIf}
  ${Else}
    RMDir "$INSTDIR"
  ${EndIf}
  !insertmacro InstallPhase "publishing_application"
  ClearErrors
  ${If} $BackupDir != ""
  ${OrIf} ${FileExists} "$INSTDIR\*.*"
    ; The kept installation folder receives the staged entries one by one.
    ; A pre-created empty folder whose handle is held by another process
    ; stays in place after RMDir and is populated the same way.
    nsExec::ExecToStack '"$PowerShell" -NoProfile -ExecutionPolicy Bypass -File "$PLUGINSDIR\installation-files.ps1" -Operation attach -Target "$INSTDIR" -Source "$StageDir" $DiagnosticArguments'
    Pop $0
    Pop $1
    StrCpy $HelperExit $0
    Call WriteInstallDiagnostic
    ${If} $0 != 0
      DetailPrint "$1"
      SetErrors
    ${EndIf}
  ${Else}
    ; Security software can briefly hold files just extracted to the staging
    ; folder, which denies renaming it. Retry for up to ten seconds and record
    ; the last Win32 error in the diagnostic instead of the previous helper's.
    StrCpy $2 0
    publish_retry:
    System::Call 'kernel32::MoveFileExW(w "$StageDir", w "$INSTDIR", i 0) i .r0 ?e'
    Pop $1
    ${If} $0 == 0
      IntOp $2 $2 + 1
      ${If} $2 < 20
        Sleep 500
        Goto publish_retry
      ${EndIf}
      StrCpy $HelperExit "win32:$1"
      Call WriteInstallDiagnostic
      SetErrors
    ${EndIf}
  ${EndIf}
  ${If} ${Errors}
    ${If} $BackupDir != ""
      Call FinishCancelledUpgrade
    ${Else}
      RMDir /r "$StageDir"
      ; A first installation has nothing to restore: remove its receipt so a
      ; retry is not refused. The helper keeps it if any entry was involved.
      nsExec::ExecToStack '"$PowerShell" -NoProfile -ExecutionPolicy Bypass -File "$PLUGINSDIR\installation-files.ps1" -Operation abandon -Target "$INSTDIR" -Receipt "$TransactionRecord" $DiagnosticArguments'
      Pop $0
      Pop $1
    ${EndIf}
    SetErrorLevel 2
    Abort "$(CageSetupRestore)"
  ${EndIf}
  ${If} $BackupDir != ""
    !insertmacro InstallPhase "cleaning_previous_application"
    DetailPrint "$(CageSetupDetail10)"
    nsExec::ExecToStack '"$PowerShell" -NoProfile -ExecutionPolicy Bypass -File "$PLUGINSDIR\installation-files.ps1" -Operation cleanup -Target "$INSTDIR" -Source "$BackupDir" -Receipt "$TransactionRecord" $DiagnosticArguments'
    Pop $0
    Pop $1
    StrCpy $HelperExit $0
    Call WriteInstallDiagnostic
    DetailPrint "$1"
    ${If} $0 == 3
      Call StopWithoutPrograms
    ${EndIf}
    ${If} $0 != 0
      DetailPrint "$(CageSetupDetail11)"
      MessageBox MB_ICONSTOP "$(CageSetupDetail12)$\r$\n$(CageSetupDetail12Fix)" /SD IDOK
      SetErrorLevel 2
      Abort "$(CageSetupDetail12)"
    ${EndIf}
  ${Else}
    !insertmacro InstallPhase "completing_file_transaction"
    nsExec::ExecToStack '"$PowerShell" -NoProfile -ExecutionPolicy Bypass -File "$PLUGINSDIR\installation-files.ps1" -Operation complete -Target "$INSTDIR" -Receipt "$TransactionRecord" $DiagnosticArguments'
    Pop $0
    Pop $1
    StrCpy $HelperExit $0
    Call WriteInstallDiagnostic
    ${If} $0 != 0
      SetErrorLevel 2
      Abort "$(CageSetupDetail13)"
    ${EndIf}
  ${EndIf}
  !insertmacro InstallPhase "registering_installation"
  ReadRegStr $PreviousLocation HKCU "${UNINSTALL_KEY}" "InstallLocation"
  WriteRegStr HKCU "${UNINSTALL_KEY}" "DisplayName" "Cage lite"
  WriteRegStr HKCU "${UNINSTALL_KEY}" "DisplayVersion" "${VERSION}"
  WriteRegStr HKCU "${UNINSTALL_KEY}" "Publisher" "Cage lite contributors"
  WriteRegStr HKCU "${UNINSTALL_KEY}" "InstallLocation" "$INSTDIR"
  WriteRegStr HKCU "${UNINSTALL_KEY}" "UninstallString" '$\"$INSTDIR\Uninstall.exe$\"'
  WriteRegStr HKCU "${UNINSTALL_KEY}" "QuietUninstallString" '$\"$INSTDIR\Uninstall.exe$\" /S'
  WriteRegStr HKCU "${UNINSTALL_KEY}" "DisplayIcon" "$INSTDIR\Cage.exe,0"
  WriteRegDWORD HKCU "${UNINSTALL_KEY}" "NoModify" 1
  WriteRegDWORD HKCU "${UNINSTALL_KEY}" "NoRepair" 1
  ; Where the user's uninstall key is read-only (some automation sandboxes),
  ; the program files stay usable but nothing is registered. The exit code
  ; stays 0, as an update must not roll back a working copy; the diagnostic
  ; says what did not register (upstream issue #1617).
  ReadRegStr $0 HKCU "${UNINSTALL_KEY}" "InstallLocation"
  ${If} $0 != $INSTDIR
    StrCpy $HelperExit "$HelperExit/registration:not_written"
    Call WriteInstallDiagnostic
  ${EndIf}
  SetOutPath "$INSTDIR"
  ${If} $DesktopShortcut == 1
    CreateShortcut "$DESKTOP\Cage.lnk" "$INSTDIR\Cage.exe"
  ${Else}
    Delete "$DESKTOP\Cage.lnk"
  ${EndIf}
  ${If} $StartMenuShortcuts == 1
    CreateDirectory "$SMPROGRAMS\Cage"
    CreateShortcut "$SMPROGRAMS\Cage\Cage.lnk" "$INSTDIR\Cage.exe"
    CreateShortcut "$SMPROGRAMS\Cage\Uninstall Cage.lnk" "$INSTDIR\Uninstall.exe"
  ${Else}
    Delete "$SMPROGRAMS\Cage\Cage.lnk"
    Delete "$SMPROGRAMS\Cage\Uninstall Cage.lnk"
    RMDir "$SMPROGRAMS\Cage"
  ${EndIf}
  WriteRegDWORD HKCU "${UNINSTALL_KEY}" "DesktopShortcut" $DesktopShortcut
  WriteRegDWORD HKCU "${UNINSTALL_KEY}" "StartMenuShortcuts" $StartMenuShortcuts
  ${If} $TrustPublisher == 1
    ; Windows asks the user to confirm adding the certificate. Declining
    ; leaves the installation as it is. certutil runs visibly: a hidden
    ; process could keep that confirmation out of sight.
    !insertmacro InstallPhase "trusting_publisher"
    SetOutPath "$PLUGINSDIR"
    File /oname=cage-lite-signing.cer "cage-lite-signing.cer"
    ExecWait '"$SYSDIR\certutil.exe" -user -addstore Root "$PLUGINSDIR\cage-lite-signing.cer"' $0
    StrCpy $HelperExit $0
    Call WriteInstallDiagnostic
    SetOutPath "$INSTDIR"
  ${EndIf}
  ; Terminals can run `cage` (#861). cage.exe edits the user PATH itself, so
  ; its type (REG_EXPAND_SZ) and any length survive. A failure leaves the
  ; installation as it is.
  !insertmacro InstallPhase "adding_user_path"
  !insertmacro SameInstallFolder "$PreviousLocation" "$INSTDIR" $0
  ${If} $PreviousLocation != ""
  ${AndIf} $0 != 1
    ; Installed into another folder than before: the entry of the old folder
    ; comes first in PATH and would keep running the old version.
    nsExec::ExecToLog /TIMEOUT=10000 '"$INSTDIR\resources\cage.exe" user-path remove "$PreviousLocation\resources"'
    Pop $0
  ${EndIf}
  nsExec::ExecToLog /TIMEOUT=10000 '"$INSTDIR\resources\cage.exe" user-path add "$INSTDIR\resources"'
  Pop $0
  ${If} $0 != 0
    StrCpy $HelperExit "$HelperExit/user_path:$0"
  ${EndIf}
  ${If} $LANGUAGE != $InstallerSystemLanguage
    ; Seed a fresh profile after a successful interactive installation.
    nsExec::ExecToLog /TIMEOUT=10000 '"$INSTDIR\resources\cage.exe" interface-language --seed-windows-id "$LANGUAGE"'
    Pop $0
  ${EndIf}
  !insertmacro InstallPhase "completed"
  ; Release before the finish page: its Run option and the new shortcuts start
  ; Cage, whose launch guard treats a held installation mutex as busy.
  System::Call 'kernel32::CloseHandle(p $InstallationMutex)'
  StrCpy $InstallationMutex ""
  SetErrorLevel 0
SectionEnd

!macro CheckUninstallTarget
  !insertmacro UninstallPhase "checking_installation_identity"
  StrCpy $1 ""
  FileOpen $0 "$INSTDIR\Cage.install-id" r
  FileRead $0 $1
  FileClose $0
  ${If} $1 != "${APP_ID}"
    StrCpy $HelperExit "identity_mismatch"
    Call un.WriteInstallDiagnostic
    SetErrorLevel 2
    Abort "$(CageSetupIdentity)"
  ${EndIf}
  !insertmacro UninstallPhase "checking_stopped_processes"
  !insertmacro CheckStopped "Cage.exe"
  !insertmacro CheckStopped "resources\cage.exe"
  !insertmacro CheckStopped "resources\mihomo.exe"
  !insertmacro CheckStopped "resources\runtime\qemu\qemu-system-x86_64.exe"
  !insertmacro CheckStopped "resources\runtime\python\python.exe"
!macroend

Function un.onInit
  !insertmacro CageSelectInstallerLanguage
  !insertmacro SelectWindowsPowerShell
  StrCpy $InstallOutcome "running"
  StrCpy $HelperExit ""
  StrCpy $DiagnosticArguments ""
  ${GetParameters} $0
  ${GetOptions} $0 "/DIAGNOSTICS=" $DiagnosticFile
  ${If} $DiagnosticFile != ""
    StrCpy $DiagnosticArguments '-Diagnostics "$DiagnosticFile.helper.json"'
  ${EndIf}
  SetShellVarContext current
  SetRegView 64
  StrCpy $TransactionRecord "$INSTDIR.cage-installation.json"
  ; An interrupted installation is repaired first, in the section.
  !insertmacro CageTransactionPending $2
  ${If} $2 != 1
    !insertmacro CheckUninstallTarget
  ${EndIf}
FunctionEnd

Section "Uninstall"
  !insertmacro UninstallPhase "acquiring_installation_lock"
  !insertmacro AcquireInstallationMutex
  InitPluginsDir
  SetOutPath "$PLUGINSDIR"
  File /oname=installation-files.ps1 "installation-files.ps1"
  File /oname=verified-file-deletion.cs "verified-file-deletion.cs"
  File /oname=install-files.json "${FILE_MANIFEST}"
  ; PowerShell 5.1 Add-Type must not resolve NSIS's native System.dll as a
  ; managed compiler reference from the plugin working directory.
  SetOutPath "$TEMP"
  !insertmacro UninstallPhase "checking_powershell_language"
  !insertmacro RequireFullLanguagePowerShell
  !insertmacro UninstallPhase "checking_pending_transaction"
  StrCpy $UninstallManifest "$PLUGINSDIR\install-files.json"
  !insertmacro CageTransactionPending $2
  ${If} $2 == 1
    StrCpy $SettleDirection "-Salvage"
    Call un.SettleInstallation
    ${If} $SettleExit != 0
      StrCpy $HelperExit "pending_install_transaction/settle_$SettleOutcome:$SettleCode"
      Call un.WriteInstallDiagnostic
      MessageBox MB_ICONSTOP "$(CageSetupDetail14)$\r$\n$SettleAdvice" /SD IDOK
      SetErrorLevel 2
      Abort "$(CageSetupDetail14)"
    ${EndIf}
    !insertmacro CheckUninstallTarget
    ; The folder can hold the other version than this uninstaller's now.
    ${If} ${FileExists} "$INSTDIR\Cage.install-files.json"
      StrCpy $UninstallManifest "$INSTDIR\Cage.install-files.json"
    ${EndIf}
  ${EndIf}
  ; Before its files go: cage.exe removes its own PATH entry.
  !insertmacro UninstallPhase "removing_user_path"
  nsExec::ExecToLog /TIMEOUT=10000 '"$INSTDIR\resources\cage.exe" user-path remove "$INSTDIR\resources"'
  Pop $0
  !insertmacro UninstallPhase "removing_owned_files"
  nsExec::ExecToStack '"$PowerShell" -NoProfile -ExecutionPolicy Bypass -File "$PLUGINSDIR\installation-files.ps1" -Operation uninstall -Target "$INSTDIR" -Manifest "$UninstallManifest" $DiagnosticArguments'
  Pop $0
  Pop $1
  StrCpy $HelperExit $0
  Call un.WriteInstallDiagnostic
  DetailPrint "$1"
  ${If} $0 != 0
    SetErrorLevel 2
    Abort "$(CageSetupDetail15)"
  ${EndIf}
  !insertmacro UninstallPhase "removing_shortcuts_and_registration"
  ; After an installation into another folder the shortcuts and the entry in
  ; Windows' list of apps lead there, not to this older copy.
  ReadRegStr $0 HKCU "${UNINSTALL_KEY}" "InstallLocation"
  !insertmacro SameInstallFolder "$0" "$INSTDIR" $1
  ${If} $0 == ""
  ${OrIf} $1 == 1
    Delete "$DESKTOP\Cage.lnk"
    Delete "$SMPROGRAMS\Cage\Cage.lnk"
    Delete "$SMPROGRAMS\Cage\Uninstall Cage.lnk"
    RMDir "$SMPROGRAMS\Cage"
    DeleteRegKey HKCU "${UNINSTALL_KEY}"
  ${EndIf}
  ${If} ${FileExists} "$INSTDIR.cage-stage.txt"
    ; An interrupted installation left the folder that this note names. Both
    ; stay while a program holds that folder, for a later installation.
    !insertmacro UninstallPhase "removing_unpacked_files"
    nsExec::ExecToStack '"$PowerShell" -NoProfile -ExecutionPolicy Bypass -File "$PLUGINSDIR\installation-files.ps1" -Operation discard-stage -Target "$INSTDIR" -Source "$INSTDIR.cage-stage.txt"'
    Pop $0
    Pop $1
    DetailPrint "$1"
  ${EndIf}
  !insertmacro UninstallPhase "removing_install_directory"
  RMDir "$INSTDIR"
SectionEnd
