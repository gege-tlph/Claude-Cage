#requires -Version 7.0
. (Join-Path $PSScriptRoot 'windows-common.ps1')
$compiler = Get-BuildCommand @('makensis.exe', 'makensis')
$root = Join-Path ([IO.Path]::GetTempPath()) ('cage-nsis-options-' + [guid]::NewGuid().ToString('N'))
$null = New-Item -Path $root -ItemType Directory
$source = Join-Path $root 'fixture.nsi'
$setup = Join-Path $root 'fixture.exe'
$report = Join-Path $root 'options.txt'
$options = Join-Path $PSScriptRoot '../packaging/windows/CageInstallerOptions.nsh'
$directoryRules = Join-Path $PSScriptRoot '../packaging/windows/CageInstallerDirectory.nsh'
$preferred = Join-Path $root 'preferred drive'
$null = New-Item -ItemType Directory -Path $preferred
try {
    # Exercise the real parser and default-directory probe only in the fixture.
    @'
Unicode true
RequestExecutionLevel user
SilentInstall silent
!include "LogicLib.nsh"
!include "${OPTIONS_FILE}"
; CreateCageStage records its failed Win32 step here (Cage.nsi declares it).
Var StageError
!include "${DIRECTORY_RULES}"
OutFile "${SETUP}"
Function .onInit
  StrCpy $DesktopShortcut "1"
  StrCpy $StartMenuShortcuts "1"
  Call ParseCageInstallOptions
  StrCpy $INSTDIR "fallback"
  !insertmacro PreferWritableInstallParent "${PREFERRED}\" "${PREFERRED}\Cage"
  FileOpen $0 "${REPORT}.directory" w
  FileWrite $0 "$INSTDIR"
  FileClose $0
  FileOpen $0 "${REPORT}" w
  FileWrite $0 "$CageInstallDirectory|$DesktopShortcut|$StartMenuShortcuts|$UpdateMode|$DiagnosticFile|$CageOptionError"
  FileClose $0
  ; Whether an uninstaller owns the shortcuts and the registration.
  !insertmacro SameInstallFolder "D:\Cage" "d:\cage\" $1
  !insertmacro SameInstallFolder "D:\Cage" "E:\Cage" $2
  !insertmacro SameInstallFolder "D:\Cage" "D:\Cage 2" $3
  !insertmacro SameInstallFolder "" "D:\Cage" $4
  FileOpen $0 "${REPORT}.folders" w
  FileWrite $0 "$1$2$3$4"
  FileClose $0
  ${If} $CageOptionError != ""
    SetErrorLevel 2
    Quit
  ${EndIf}
FunctionEnd
Section
SectionEnd
'@ | Set-Content -LiteralPath $source -Encoding utf8
    Invoke-BuildTool $compiler @('/V2', '/INPUTCHARSET', 'UTF8', "/DOPTIONS_FILE=$options", "/DDIRECTORY_RULES=$directoryRules", "/DPREFERRED=$preferred", "/DSETUP=$setup", "/DREPORT=$report", $source)
    function Check-InstallerOptions([string]$Arguments, [int]$Code, [string]$Expected) {
        $process = Start-Process -FilePath $setup -ArgumentList $Arguments -PassThru
        try {
            if (-not $process.WaitForExit(15000)) { $process.Kill(); throw 'Installer argument fixture timed out.' }
            $actual = Get-Content -LiteralPath $report -Raw
            if ($process.ExitCode -ne $Code -or $actual -notmatch $Expected) {
                throw "Unexpected installer options for '$Arguments': exit $($process.ExitCode), '$actual'."
            }
        } finally { $process.Dispose() }
    }
    Check-InstallerOptions '/S /UPDATE /DESKTOPSHORTCUT=0 /STARTMENUSHORTCUT=1 /DIAGNOSTICS="D:\Test Folder\report.json" /D=D:\Cage Builds\Cage' 0 '^D:\\Cage Builds\\Cage\|0\|1\|1\|D:\\Test Folder\\report\.json\|$'
    Check-InstallerOptions '/S /STARTMENUSHORTCUT=0 /DESKTOPSHORTCUT=1' 0 '^\|1\|0\|0\|\|$'
    Check-InstallerOptions '/S /UPDATE /D=D:\Cage /DESKTOPSHORTCUT=0 /STARTMENUSHORTCUT=0' 2 '/D= must be the last option'
    Check-InstallerOptions '/S /D=D:\Cage /D=D:\Other' 2 '/D= must be the last option'
    Check-InstallerOptions '/S /D="D:\Cage Builds\Cage"' 2 '/D= must be the last option'
    Check-InstallerOptions '/S "/D=D:\Cage Builds\Cage"' 2 '/D= must be the last option'
    Check-InstallerOptions '/S /D=Cage' 2 '/D= must be the last option'
    Check-InstallerOptions '/S /DESKTOPSHORTCUT=00 /D=D:\Cage' 2 'DESKTOPSHORTCUT must be 0 or 1'
    if ((Get-Content -LiteralPath "$report.directory" -Raw) -ne (Join-Path $preferred 'Cage')) { throw 'Writable preferred drive was skipped.' }
    if (Get-ChildItem -LiteralPath $preferred -Force) { throw 'Default-directory probe left a file or directory behind.' }

    # Deny creation only on this isolated directory, never on the actual drive.
    $acl = Get-Acl -LiteralPath $preferred
    $denied = Get-Acl -LiteralPath $preferred
    $denied.AddAccessRule([Security.AccessControl.FileSystemAccessRule]::new(
        [Security.Principal.WindowsIdentity]::GetCurrent().User, 'CreateFiles,CreateDirectories', 'Deny'))
    try {
        Set-Acl -LiteralPath $preferred -AclObject $denied
        Check-InstallerOptions '/S' 0 '^\\|1\\|1\\|0\\|\\|$'
        if ((Get-Content -LiteralPath "$report.directory" -Raw) -ne 'fallback') { throw 'Unwritable preferred drive was selected.' }
    } finally { Set-Acl -LiteralPath $preferred -AclObject $acl }
    if ((Get-Content -LiteralPath "$report.folders" -Raw) -ne '1000') { throw "Installation folders were compared wrongly: $(Get-Content -LiteralPath "$report.folders" -Raw)" }
    Write-Host 'Windows installer argument and default-directory tests passed.'

    # An interrupted installation at the start of the installer: the real
    # include repairs it and the installation goes on, or it says what is in
    # the way and stops. This fixture only settles a folder of its own.
    $packaging = Join-Path $PSScriptRoot '../packaging/windows'
    $strings = Join-Path $root 'strings.nsh'
    [IO.File]::WriteAllLines($strings, [string[]]@(Get-Content -LiteralPath (Join-Path $packaging 'CageInstallerLanguages.nsh') -Encoding utf8 | Where-Object { $_ -match '^LangString Cage(Settle|SetupDetail5 )' }), [Text.UTF8Encoding]::new($true))
    @'
Unicode true
RequestExecutionLevel user
SilentInstall silent
OutFile "${SETUP}"
!include "LogicLib.nsh"
LoadLanguageFile "${NSISDIR}\Contrib\Language files\English.nlf"
LoadLanguageFile "${NSISDIR}\Contrib\Language files\SimpChinese.nlf"
Var PowerShell
Var TransactionRecord
Var DiagnosticArguments
!include "${PACKAGING}\CageInstallerRecovery.nsh"
!include "${STRINGS}"
!insertmacro CageSettleFunctions ""
Function .onInit
  StrCpy $DiagnosticArguments ""
  StrCpy $PowerShell "$WINDIR\Sysnative\WindowsPowerShell\v1.0\powershell.exe"
  ReadEnvStr $0 CAGE_FIXTURE_LANGUAGE
  ${If} $0 == "zh"
    StrCpy $LANGUAGE ${LANG_SIMPCHINESE}
  ${Else}
    StrCpy $LANGUAGE ${LANG_ENGLISH}
  ${EndIf}
FunctionEnd
Section
  StrCpy $TransactionRecord "$INSTDIR.cage-installation.json"
  FileOpen $9 "${SETUP}.txt" w
  !insertmacro CageTransactionPending $2
  FileWriteUTF16LE $9 "pending $2$\n"
  ${If} $2 == 1
    InitPluginsDir
    SetOutPath "$PLUGINSDIR"
    File "${PACKAGING}\installation-files.ps1"
    File "${PACKAGING}\verified-file-deletion.cs"
    SetOutPath "$TEMP"
    StrCpy $SettleDirection ""
    Call SettleInstallation
    FileWriteUTF16LE $9 "$SettleOutcome$\n"
    ${If} $SettleExit != 0
      FileWriteUTF16LE $9 "$(CageSetupDetail5)$\n$SettleAdvice$\n"
      FileClose $9
      SetErrorLevel 2
      Abort
    ${EndIf}
  ${EndIf}
  FileWriteUTF16LE $9 "continued$\n"
  FileClose $9
SectionEnd
'@ | Set-Content -LiteralPath $source -Encoding utf8
    $setup = Join-Path $root 'settle.exe'
    Invoke-BuildTool $compiler @('/V2', '/INPUTCHARSET', 'UTF8', "/DPACKAGING=$((Resolve-Path $packaging).Path)", "/DSTRINGS=$strings", "/DSETUP=$setup", $source)
    $shell = Join-Path $env:SystemRoot 'System32/WindowsPowerShell/v1.0/powershell.exe'
    function Invoke-Helper([string[]]$Arguments) {
        $output = & $shell -NoProfile -ExecutionPolicy Bypass -File (Join-Path $packaging 'installation-files.ps1') @Arguments 2>&1 | Out-String
        if ($LASTEXITCODE -ne 0) { throw "The installation helper failed: $output" }
    }
    function Write-App([string]$Path, [string]$Version) {
        $null = New-Item -ItemType Directory -Path (Join-Path $Path 'resources') -Force
        [IO.File]::WriteAllText("$Path\Cage.install-id", 'io.github.lee-xeo.claude-cage')
        [IO.File]::WriteAllText("$Path\Cage.exe", "launcher $Version")
        [IO.File]::WriteAllText("$Path\resources\cage.exe", "backend $Version")
        $files = @('Cage.install-id', 'Cage.exe', 'resources/cage.exe' | ForEach-Object { @{path = $_; sha256 = (Get-FileHash -LiteralPath "$Path/$_").Hash.ToLowerInvariant()} })
        @{version = 1; files = $files} | ConvertTo-Json -Depth 4 | Set-Content -LiteralPath "$Path\Cage.install-files.json" -Encoding utf8
        [IO.File]::WriteAllText("$Path\Uninstall.exe", "uninstaller $Version")
    }
    function Invoke-SettleFixture([string]$Target, [string]$Language, [int]$Code) {
        $env:CAGE_FIXTURE_LANGUAGE = $Language
        # NSIS takes everything after /D= as the folder.
        $process = Start-Process -FilePath $setup -ArgumentList "/S /D=$Target" -PassThru
        try {
            if (-not $process.WaitForExit(60000)) { $process.Kill(); throw 'The recovery fixture timed out.' }
            $lines = [IO.File]::ReadAllLines("$setup.txt", [Text.Encoding]::Unicode)
            if ($process.ExitCode -ne $Code) { throw "The recovery fixture returned $($process.ExitCode): $($lines -join ' / ')" }
            return $lines
        } finally { $process.Dispose(); $env:CAGE_FIXTURE_LANGUAGE = $null }
    }
    $folder = Join-Path $root ('recover ' + [char]0x5B89 + [char]0x88C5)
    $target = "$folder\Cage"; $stage = "$folder\nsaC0DE.tmp"; $backup = "$folder\nsaBEEF.tmp"; $record = "$target.cage-installation.json"
    Write-App $target 'old'
    if ((Invoke-SettleFixture $target 'en' 0) -join '|' -ne 'pending 0|continued') { throw 'The installer looked for an interruption where none was.' }
    Write-App $stage 'new'
    Invoke-Helper @('-Operation', 'prepare', '-Target', $stage, '-Source', $target, '-Backup', $backup, '-Receipt', $record, '-KeepInPlace', 'CageData', '-Deferred')
    Invoke-Helper @('-Operation', 'detach', '-Target', $backup, '-Source', $target, '-Receipt', $record)
    if (Test-Path -LiteralPath "$target\resources") { throw 'The recovery fixture is not interrupted.' }
    $held = [IO.File]::Open("$backup\resources\cage.exe", 'Open', 'Read', 'Read')
    try {
        foreach ($language in 'zh', 'en') {
            $lines = Invoke-SettleFixture $target $language 2
            $path = "$backup\resources"
            $wanted = if ($language -eq 'zh') { "安装失败，原因是上次中断的安装没能恢复：$path 正在被其他程序使用，或没有权限移动（错误码 5）。文件都已保留。" }
                else { "Couldn't install: the installation that was interrupted earlier can't be repaired: $path is in use by another program, or can't be moved (error 5). All files are kept." }
            if ($lines[0] -ne 'pending 1' -or $lines[1] -ne 'in_use' -or $lines[2] -ne $wanted -or $lines.Count -ne 4) { throw "The installer explained a blocked recovery as: $($lines -join ' / ')" }
        }
    } finally { $held.Dispose() }
    if ((Invoke-SettleFixture $target 'zh' 0) -join '|' -ne 'pending 1|previous|continued') { throw 'The installer did not repair an interrupted installation.' }
    if ([IO.File]::ReadAllText("$target\resources\cage.exe") -ne 'backend old' -or [IO.File]::ReadAllText("$target\Cage.exe") -ne 'launcher old' -or @(Get-ChildItem -LiteralPath $folder).Count -ne 1) { throw 'The repaired installation is not the previous one.' }
    Write-Host 'Windows installer recovery fixture passed.'
} finally { Remove-Item -LiteralPath $root -Recurse -Force }
