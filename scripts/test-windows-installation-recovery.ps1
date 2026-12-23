#requires -Version 5.1
# Stops the installer's file transaction before every change it makes, as a
# power cut or an ended process would, and lets the settle operation of
# installation-files.ps1 repair each of those states. Works only in its own
# temporary folder; no installer runs.
param([string[]]$Only)
$ErrorActionPreference = 'Stop'
if ($env:OS -ne 'Windows_NT') { throw 'The interrupted installation tests need Windows.' }
$packaging = Join-Path $PSScriptRoot '../packaging/windows'
# Windows PowerShell 5.1 takes square brackets in some paths for a pattern.
$root = Join-Path ([IO.Path]::GetTempPath()) ('cage-recovery [恢复 测试] ' + [guid]::NewGuid().ToString('N').Substring(0, 8))
$checks = 0
$runs = 0
function Check([bool]$Value, [string]$Message) {
    if (!$Value) { throw $Message }
    $script:checks++
}

# Counts every change and throws at the chosen one. After that each further
# change throws as well, so no handler of the script can tidy up: the folders
# stay as they were when the computer went off.
Add-Type -TypeDefinition @'
using System;
using System.IO;
public static class Interruption
{
    public static int Count, At;
    public static bool Stopped, NoLinks;
    public static void Arm(int at) { Count = 0; At = at; Stopped = false; }
    public static void Step()
    {
        if (Stopped) throw new InvalidOperationException("already stopped");
        if (++Count == At) { Stopped = true; throw new InvalidOperationException("stopped"); }
    }
}
public static class FullDisk
{
    // Renaming and deleting still work.
    public static bool On;
    public static void Write() { if (On) throw new IOException("disk full", unchecked((int)0x80070070)); }
}
public static class InterruptedFile
{
    public static void Move(string from, string to) { Interruption.Step(); File.Move(from, to); }
    public static void Copy(string from, string to) { Interruption.Step(); File.Copy(from, to); }
    public static void Delete(string path) { Interruption.Step(); File.Delete(path); }
}
public static class InterruptedDirectory
{
    public static DirectoryInfo CreateDirectory(string path) { if (!Directory.Exists(path)) Interruption.Step(); return Directory.CreateDirectory(path); }
    public static void Move(string from, string to) { Interruption.Step(); Directory.Move(from, to); }
    public static void Delete(string path) { Interruption.Step(); Directory.Delete(path); }
    public static void Delete(string path, bool recursive) { Interruption.Step(); Directory.Delete(path, recursive); }
}
'@
Add-Type -Path (Join-Path $packaging 'verified-file-deletion.cs')
function Global:Stop-FlushedWrite { [FullDisk]::Write() }
function Global:Stop-VerifiedDelete($Stream) { [Interruption]::Step(); [CageVerifiedFile]::Delete($Stream) }
function Global:Stop-VerifiedReplace([string]$From, [string]$To) { [Interruption]::Step(); [CageVerifiedFile]::Replace($From, $To) }
function Global:Stop-VerifiedLink([string]$To, [string]$From) {
    [Interruption]::Step()
    if ([Interruption]::NoLinks) { throw 'This volume has no hard links.' }
    [CageVerifiedFile]::Link($To, $From)
}

[IO.Directory]::CreateDirectory($root) | Out-Null
$root = (Get-Item -LiteralPath $root).FullName
$helper = Join-Path $root 'installation-files.ps1'
$text = [IO.File]::ReadAllText((Join-Path $packaging 'installation-files.ps1'))
foreach ($call in @(
    @('[IO.File]::Move($From, $To, $true)', '[IO.File]::Move($From, $To)'),
    @('[IO.File]::Move(', '[InterruptedFile]::Move('), @('[IO.File]::Copy(', '[InterruptedFile]::Copy('), @('[IO.File]::Delete(', '[InterruptedFile]::Delete('),
    @('[IO.Directory]::CreateDirectory(', '[InterruptedDirectory]::CreateDirectory('), @('[IO.Directory]::Move(', '[InterruptedDirectory]::Move('), @('[IO.Directory]::Delete(', '[InterruptedDirectory]::Delete('),
    @('[CageVerifiedFile]::Delete($stream)', '(Stop-VerifiedDelete $stream)'), @('[CageVerifiedFile]::Replace($From, $To)', '(Stop-VerifiedReplace $From $To)'), @('[CageVerifiedFile]::Link($To, $From)', '(Stop-VerifiedLink $To $From)'),
    @('        Write-Flushed $temporary $bytes', '        Stop-FlushedWrite; Write-Flushed $temporary $bytes'), @('Start-Sleep -Milliseconds 100', ''),
    # What reaches the disk cannot be tested here, and waiting for it takes half the time.
    @('.Flush($true)', '.Flush()'))) {
    if (!$text.Contains($call[0])) { throw ('The installation helper no longer calls ' + $call[0]) }
    $text = $text.Replace($call[0], $call[1])
}
$code = $text -replace '(?m)^\s*#.*$', ''
foreach ($call in @('Remove-Item', 'Move-Item', 'Rename-Item', 'Copy-Item', 'New-Item', '[IO.File]::Replace(')) {
    if ($code.Contains($call)) { throw ('The installation helper changes files where this test cannot stop it: ' + $call) }
}
[IO.File]::WriteAllText($helper, $text, [Text.UTF8Encoding]::new($true))
[IO.File]::Copy((Join-Path $packaging 'verified-file-deletion.cs'), (Join-Path $root 'verified-file-deletion.cs'))

function Write-File([string]$Path, [string]$Value) {
    [IO.Directory]::CreateDirectory((Split-Path $Path -Parent)) | Out-Null
    [IO.File]::WriteAllText($Path, $Value)
}
function Write-App([string]$Path, [string]$Version) {
    Write-File "$Path\Cage.install-id" 'io.github.lee-xeo.claude-cage'
    Write-File "$Path\Cage.exe" "launcher $Version"
    Write-File "$Path\LICENSE.txt" 'license'
    Write-File "$Path\only-in-$Version.txt" $Version
    Write-File "$Path\resources\cage.exe" "backend $Version"
    Write-File "$Path\resources\customizable.txt" "default $Version"
    Write-File "$Path\resources\runtime\library.dll" "library $Version"
    if ($Version -eq 'new') { Write-File "$Path\readme.txt" 'program readme' }
    # As the build writes it; prepare adds Uninstall.exe.
    $files = @(Get-ChildItem -LiteralPath $Path -File -Recurse | ForEach-Object {
        @{path = $_.FullName.Substring($Path.Length + 1).Replace('\', '/'); sha256 = (Get-FileHash -LiteralPath $_.FullName).Hash.ToLowerInvariant()}
    })
    Write-File "$Path\Uninstall.exe" "uninstaller $Version"
    @{version = 1; files = $files} | ConvertTo-Json -Depth 4 | Set-Content -LiteralPath "$Path\Cage.install-files.json" -Encoding UTF8
}
function Invoke-Operation([hashtable]$Arguments) { & $helper @Arguments *> $null }
# Every entry below a folder with its content; links are not followed, and
# the random part of a preserved-files folder reads the same each time.
function Read-Folder([string]$Path) {
    $entries = [Collections.Generic.SortedDictionary[string,string]]::new([StringComparer]::Ordinal)
    $pending = [Collections.Generic.Queue[string]]::new()
    if ([IO.Directory]::Exists($Path)) { $pending.Enqueue($Path) }
    while ($pending.Count) {
        foreach ($entry in Get-ChildItem -LiteralPath $pending.Dequeue() -Force) {
            $name = $entry.FullName.Substring($Path.Length + 1) -replace '[0-9a-f]{32}', '<id>'
            if ($entry.Attributes -band [IO.FileAttributes]::ReparsePoint) { $entries[$name] = '<link>' }
            elseif ($entry.PSIsContainer) { $entries[$name] = '<folder>'; $pending.Enqueue($entry.FullName) }
            elseif ($name -eq 'Cage.install-files.json') {
                $listed = @(([IO.File]::ReadAllText($entry.FullName) | ConvertFrom-Json).files | ForEach-Object { $_.path + ' ' + $_.sha256.Substring(0, 8) } | Sort-Object)
                $entries[$name] = $listed -join ', '
            } else { $entries[$name] = [IO.File]::ReadAllText($entry.FullName) }
        }
    }
    return (@($entries.GetEnumerator() | ForEach-Object { $_.Key + '=' + $_.Value }) -join "`n")
}
function Remove-Folder([string]$Path) {
    foreach ($entry in Get-ChildItem -LiteralPath $Path -Force) {
        if ($entry.Attributes -band [IO.FileAttributes]::Directory) {
            if (!($entry.Attributes -band [IO.FileAttributes]::ReparsePoint)) { Remove-Folder $entry.FullName }
            [IO.Directory]::Delete($entry.FullName)
        } else { [IO.File]::Delete($entry.FullName) }
    }
}

function Copy-Folder([string]$From, [string]$To) {
    [IO.Directory]::CreateDirectory($To) | Out-Null
    foreach ($file in [IO.Directory]::GetFiles($From)) { [IO.File]::Copy($file, (Join-Path $To ([IO.Path]::GetFileName($file)))) }
    foreach ($folder in [IO.Directory]::GetDirectories($From)) { Copy-Folder $folder (Join-Path $To ([IO.Path]::GetFileName($folder))) }
}

# One computer: the installation folder, its neighbours and a disk elsewhere.
$id = [guid]::NewGuid().ToString()
$templates = @{}
function New-Computer([string]$Kind) {
    $script:runs++
    $folder = Join-Path $root ('c' + $runs)
    $computer = @{
        folder = $folder; target = "$folder\Cage"; receipt = "$folder\Cage.cage-installation.json"; report = "$folder\report.txt"
        stage = "$folder\nsaC0DE.tmp"; backup = "$folder\nsaBEEF.tmp"; first = $Kind -like 'first*'; before = 'old'; after = 'new'
    }
    if ($computer.first) { $computer.backup = $null }
    if ($Kind -like 'rollback*') {
        $computer.before = 'new'; $computer.after = 'old'
        $computer.stage = $computer.target + '.restore-' + $id; $computer.backup = $computer.target + '.failed-' + $id
    }
    if ($Kind -like 'same*') { $computer.before = 'new' }
    if ($Kind -like 'reused*') { $computer.before = $null }
    if (!$templates.ContainsKey($Kind)) {
        $templates[$Kind] = Join-Path $root ('template-' + $Kind)
        New-Template $computer $Kind
        # Made after the copy: a copy would follow it.
        Copy-Folder $folder $templates[$Kind]
    } else { Copy-Folder $templates[$Kind] $folder }
    if (!$computer.first) {
        & "$env:SystemRoot\System32\cmd.exe" /d /c mklink /J "$($computer.target)\CageData" "$folder\elsewhere" | Out-Null
        if ($LASTEXITCODE -ne 0) { throw 'Could not make the CageData link.' }
    }
    return $computer
}
function New-Template($Computer, [string]$Kind) {
    [IO.Directory]::CreateDirectory($Computer.folder) | Out-Null
    Write-App $Computer.stage $Computer.after
    if ($Computer.first) {
        if ($Kind -eq 'first-existing-folder') { [IO.Directory]::CreateDirectory($Computer.target) | Out-Null }
        return
    }
    $folder = $Computer.folder
    $seed = @{Operation = 'prepare'; Source = "$folder\none"; Receipt = "$folder\seed.json"}
    Write-File "$folder\elsewhere\disk.img" 'environment disk'
    if ($Computer.before) {
        Write-App $Computer.target $Computer.before
        # The list of an installed application is the installer's own.
        Invoke-Operation ($seed + @{Target = $Computer.target}); [IO.File]::Delete("$folder\seed.json")
    } else {
        # Cleaned by hand; the installer has given it its marker again.
        Write-File "$($Computer.target)\Cage.install-id" 'io.github.lee-xeo.claude-cage'
    }
    if ($Kind -like 'rollback*') { Invoke-Operation ($seed + @{Target = $Computer.stage}); [IO.File]::Delete("$folder\seed.json") }
    if ($Kind -like '*-plain*') { return }
    Write-File "$($Computer.target)\my project\work.txt" 'project'
    [IO.Directory]::CreateDirectory("$($Computer.target)\empty project") | Out-Null
    Write-File "$($Computer.target)\notes.txt" 'notes'
    Write-File "$($Computer.target)\resources\mine\nested.txt" 'nested'
    Write-File "$($Computer.target)\resources\added.dll" 'added library'
    if (!$Computer.before) { return }
    # Its list lost, every old program file counts as somebody's own.
    if ($Kind -eq 'unlisted') { [IO.File]::Delete("$($Computer.target)\Cage.install-files.json") }
    if ($Computer.before -eq 'old') { Write-File "$($Computer.target)\readme.txt" 'personal readme' }
    Write-File "$($Computer.target)\resources\customizable.txt" 'customized'
    Write-File "$($Computer.target)\Cage-preserved-files\earlier\old.txt" 'kept before'
}
# The transaction as the installer and the updater's rollback run it.
function Invoke-Transaction($Computer, [string]$Kind) {
    $prepare = @{Operation = 'prepare'; Target = $Computer.stage; Source = $Computer.target; Receipt = $Computer.receipt; KeepInPlace = 'CageData'}
    if ($Computer.first) {
        Invoke-Operation $prepare
        if ($Kind -eq 'first-existing-folder') { Invoke-Operation @{Operation = 'attach'; Target = $Computer.target; Source = $Computer.stage} }
        else { [InterruptedDirectory]::Move($Computer.stage, $Computer.target) }
        Invoke-Operation @{Operation = 'complete'; Target = $Computer.target; Receipt = $Computer.receipt}
        return
    }
    $prepare.Backup = $Computer.backup; $prepare.Deferred = $true
    if ($Kind -like 'rollback*') { $prepare.LegacyTarget = $true }
    if ($Kind -like 'legacy*') {
        # Up to 0.3.4: one record name, no field added since, and Cage.exe
        # moved in its turn like any other entry.
        $prepare.Remove('Deferred')
        Invoke-Operation $prepare
        $record = [IO.File]::ReadAllText($Computer.receipt) | ConvertFrom-Json
        foreach ($field in @('launcher', 'stageEntries')) { $record.PSObject.Properties.Remove($field) }
        $record | ConvertTo-Json -Depth 6 | Set-Content -LiteralPath $Computer.receipt -Encoding UTF8
        [InterruptedDirectory]::CreateDirectory($Computer.backup) | Out-Null
        Move-LegacyEntries $Computer.target $Computer.backup
        Invoke-Operation @{Operation = 'move'; Target = $Computer.stage; Source = $Computer.backup; Receipt = $Computer.receipt}
        if ($Kind -eq 'legacy-undone') {
            # Its own way back after a failure.
            Invoke-Operation @{Operation = 'restore'; Target = $Computer.backup; Source = $Computer.stage; Receipt = $Computer.receipt}
            Move-LegacyEntries $Computer.backup $Computer.target
            [InterruptedDirectory]::Delete($Computer.backup)
            Invoke-Operation @{Operation = 'complete'; Target = $Computer.target; Receipt = $Computer.receipt}
            return
        }
        Move-LegacyEntries $Computer.stage $Computer.target
        [InterruptedDirectory]::Delete($Computer.stage)
    } else {
        Invoke-Operation $prepare
        Invoke-Operation @{Operation = 'detach'; Target = $Computer.backup; Source = $Computer.target; Receipt = $Computer.receipt}
        Invoke-Operation @{Operation = 'move'; Target = $Computer.stage; Source = $Computer.backup; Receipt = $Computer.receipt}
        if ($Kind -eq 'undone') { Invoke-Settle $Computer @{Direction = 'back'}; return }
        Invoke-Operation @{Operation = 'attach'; Target = $Computer.target; Source = $Computer.stage; Receipt = $Computer.receipt}
    }
    Invoke-Operation @{Operation = 'cleanup'; Target = $Computer.target; Source = $Computer.backup; Receipt = $Computer.receipt}
}
function Move-LegacyEntries([string]$From, [string]$To) {
    foreach ($entry in @(Get-ChildItem -LiteralPath $From -Force)) {
        if ($entry.Name -eq 'CageData') { continue }
        if ($entry.PSIsContainer) { [InterruptedDirectory]::Move($entry.FullName, (Join-Path $To $entry.Name)) }
        else { [InterruptedFile]::Move($entry.FullName, (Join-Path $To $entry.Name)) }
    }
}
function Invoke-Settle($Computer, [hashtable]$More = @{}) {
    Invoke-Operation (@{Operation = 'settle'; Target = $Computer.target; Receipt = $Computer.receipt; ReportFile = $Computer.report} + $More)
}
# True when the action ran to its end before the chosen change came.
function Invoke-Interrupted([int]$At, [scriptblock]$Action) {
    [Interruption]::Arm($At)
    try { & $Action; $finished = $true }
    catch { if (![Interruption]::Stopped) { throw }; $finished = $false }
    # A handler can swallow the interruption and return.
    if ([Interruption]::Stopped) { $finished = $false }
    [Interruption]::Arm(0)
    return $finished
}
# What a double click on the shortcut finds: Cage.exe, complete, of one of
# the two versions; and never a version that cannot repair the folder while
# its updates would be refused.
function Check-Launcher($Computer, [string]$State) {
    $launcher = $Computer.target + '\Cage.exe'
    if (!$Computer.before -and !(Test-Path -LiteralPath $launcher)) { return }
    Check (Test-Path -LiteralPath $launcher -PathType Leaf) "Cage.exe is missing: $State"
    $present = [IO.File]::ReadAllText($launcher)
    Check ($present -in @("launcher $($Computer.before)", "launcher $($Computer.after)")) "Cage.exe is incomplete: $State"
    if ($present -ne "launcher $($Computer.after)") { Check (!(Test-Path -LiteralPath $Computer.receipt)) "The previous version is blocked by a record: $State" }
}

$expected = @{}
function Expected-Folders([string]$Kind) {
    if (!$expected.ContainsKey($Kind)) {
        $computer = New-Computer $Kind
        $before = Read-Folder $computer.target
        [Interruption]::Arm(0)
        Invoke-Transaction $computer $Kind
        $changes = [Interruption]::Count
        $undone = $Kind -in @('undone', 'legacy-undone')
        $after = if ($undone) { $before } else { Read-Folder $computer.target }
        if ($undone) { Check ((Read-Folder $computer.target) -eq $before) "Going back changed the installation: $Kind" }
        else { Check ([IO.File]::ReadAllText($computer.target + '\Cage.exe') -eq "launcher $($computer.after)") "The transaction did not finish: $Kind" }
        Check-Settled $computer $Kind 'none'
        $expected[$Kind] = @{before = $before; after = $after; changes = $changes}
        Remove-Computer $computer
    }
    return $expected[$Kind]
}
function Check-Settled($Computer, [string]$State, [string]$Outcome) {
    if ($Outcome -eq 'none' -and $Computer.stage -like '*.tmp' -and (Test-Path -LiteralPath $Computer.stage)) {
        # Stopped before there was a record: the next installation deletes
        # what this one unpacked, by its note.
        $note = $Computer.folder + '\note'
        [IO.File]::WriteAllText($note, $Computer.stage, [Text.Encoding]::Unicode)
        Invoke-Operation @{Operation = 'discard-stage'; Target = $Computer.target; Source = $note}
        Check (!(Test-Path -LiteralPath $note)) "The note of an unpacked folder stayed: $State"
    }
    # The updater's copy of the previous version stays unless it was installed.
    $left = @(Get-ChildItem -LiteralPath $Computer.folder -Force | Where-Object {
        $_.Name -notin @('Cage', 'elsewhere', 'report.txt') -and
        !($_.Name -like 'Cage.restore-*' -and $Outcome -in @('none', 'installed'))
    } | ForEach-Object Name)
    Check (!$left.Count) ("Left beside the installation: " + ($left -join ', ') + ": $State")
    if (!$Computer.first) { Check ([IO.File]::ReadAllText("$($Computer.folder)\elsewhere\disk.img") -eq 'environment disk') "CageData changed: $State" }
}
function Check-Repaired($Computer, [string]$Kind, [string]$State, [bool]$Pending) {
    $folders = Expected-Folders $Kind
    $outcome = [IO.File]::ReadAllLines($Computer.report, [Text.Encoding]::Unicode)[0]
    $now = Read-Folder $Computer.target
    $names = if ($Kind -like 'rollback*') { @{before = 'installed'; after = 'previous'} } else { @{before = 'previous'; after = 'installed'} }
    $version = if ($now -ceq $folders.before -or ($Computer.first -and !$now)) { 'before' } elseif ($now -ceq $folders.after) { 'after' } else {
        $lines = $now -split "`n"
        foreach ($name in @('before', 'after')) { foreach ($line in Compare-Object $lines ($folders.$name -split "`n")) { Write-Host "  not as $name the update: $($line.SideIndicator) $($line.InputObject)" } }
        throw "The installation is neither version whole ($outcome): $State"
    }
    # The settling that was stopped can have removed the record already.
    Check ($outcome -eq $(if ($Pending) { $names.$version } else { 'none' }) -or ($Kind -like 'same*' -and $outcome -in $names.Values)) "The version $version the update is in place, the report says $($outcome): $State"
    Check-Settled $Computer $State $outcome
}
function Remove-Computer($Computer) { Remove-Folder $Computer.folder; [IO.Directory]::Delete($Computer.folder) }

function Read-Report($Computer) { return [IO.File]::ReadAllLines($Computer.report, [Text.Encoding]::Unicode) }
# Runs the steps of the transaction up to the one named.
function Start-Transaction($Computer, [string]$Until) {
    $legacy = $Computer.stage -like '*.restore-*'
    foreach ($step in @(
        @{Operation = 'prepare'; Target = $Computer.stage; Source = $Computer.target; Backup = $Computer.backup; KeepInPlace = 'CageData'; Deferred = $true; LegacyTarget = $legacy},
        @{Operation = 'detach'; Target = $Computer.backup; Source = $Computer.target},
        @{Operation = 'move'; Target = $Computer.stage; Source = $Computer.backup},
        @{Operation = 'attach'; Target = $Computer.target; Source = $Computer.stage})) {
        Invoke-Operation ($step + @{Receipt = $Computer.receipt})
        if ($step.Operation -eq $Until) { return }
    }
}
function Check-SettleFails($Computer, [string]$Cause, [string]$Path, [string]$State) {
    if (Test-Path -LiteralPath $Computer.report) { [IO.File]::Delete($Computer.report) }
    $before = Read-Folder $Computer.folder
    $failed = $false
    try { Invoke-Settle $Computer } catch { $failed = $true }
    $report = Read-Report $Computer
    Check ($failed -and $report[0] -eq $Cause) "Settling reported $($report[0]) instead of $($Cause): $State"
    if ($Path) { Check ($report[1] -eq $Path) "Settling named $($report[1]) instead of $($Path): $State" }
    [IO.File]::Delete($Computer.report)
    if ($Cause -in @('unreadable', 'unclear')) { Check ((Read-Folder $Computer.folder) -ceq $before) "Settling changed what it could not tell: $State" }
}
function Test-States {
    [Interruption]::Arm(0); [Interruption]::NoLinks = $false
    $whole = Expected-Folders 'update'

    # A program holds a file of the previous application open. The report
    # names what cannot move; once it is closed the same call succeeds.
    $computer = New-Computer 'update'; Start-Transaction $computer 'move'
    $held = [IO.File]::Open("$($computer.backup)\resources\cage.exe", 'Open', 'Read', 'Read')
    try { Check-SettleFails $computer 'in_use' "$($computer.backup)\resources" 'a held program file' } finally { $held.Dispose() }
    Check-Launcher $computer 'a held program file'
    Invoke-Settle $computer
    Check-Repaired $computer 'update' 'a program file held before' $true
    Remove-Computer $computer

    # A full disk takes no more records. Going back does without them; what
    # has to go on says so and works once there is room.
    $computer = New-Computer 'update'; Start-Transaction $computer 'move'
    [FullDisk]::On = $true
    try { Invoke-Settle $computer } finally { [FullDisk]::On = $false }
    Check-Repaired $computer 'update' 'a full disk' $true
    Remove-Computer $computer
    $computer = New-Computer 'rollback'; Start-Transaction $computer 'detach'
    [FullDisk]::On = $true
    try { Check-SettleFails $computer 'disk_full' '' 'a rollback on a full disk' } finally { [FullDisk]::On = $false }
    Check-Launcher $computer 'a rollback on a full disk'
    Invoke-Settle $computer
    Check-Repaired $computer 'rollback' 'a full disk before' $true
    Remove-Computer $computer

    # A held program file stops detach: everything is back, the staged copy
    # is complete, and the next attempt works.
    $computer = New-Computer 'rollback'; Start-Transaction $computer 'prepare'
    $before = Read-Folder $computer.target; $stage = Read-Folder $computer.stage
    $held = [IO.File]::Open("$($computer.target)\resources\cage.exe", 'Open', 'Read', 'Read')
    $failed = $false
    try { Invoke-Operation @{Operation = 'detach'; Target = $computer.backup; Source = $computer.target; Receipt = $computer.receipt} } catch { $failed = $true } finally { $held.Dispose() }
    Check ($failed -and (Read-Folder $computer.target) -ceq $before -and (Read-Folder $computer.stage) -ceq $stage) 'A failed detach changed the installation or the staged copy.'
    Check (!(Test-Path -LiteralPath $computer.backup) -and !(Test-Path -LiteralPath $computer.receipt)) 'A failed detach left its backup folder or a blocking record.'
    Invoke-Operation @{Operation = 'detach'; Target = $computer.backup; Source = $computer.target; Receipt = $computer.receipt}
    Invoke-Settle $computer
    Check-Repaired $computer 'rollback' 'a repeated detach' $true
    Remove-Computer $computer

    # The staged folder cannot be deleted once it is empty: that is no failure.
    $computer = New-Computer 'update'; Start-Transaction $computer 'move'
    $start = New-Object Diagnostics.ProcessStartInfo 'cmd.exe', '/c ping -n 60 127.0.0.1 >nul'
    $start.WorkingDirectory = $computer.stage; $start.UseShellExecute = $false; $start.CreateNoWindow = $true
    $worker = [Diagnostics.Process]::Start($start)
    try {
        $deadline = [DateTime]::UtcNow.AddSeconds(10)
        while (!@(Get-CimInstance Win32_Process -Filter "ParentProcessId = $($worker.Id) AND Name = 'PING.EXE'").Count -and [DateTime]::UtcNow -lt $deadline) { Start-Sleep -Milliseconds 100 }
        Invoke-Operation @{Operation = 'attach'; Target = $computer.target; Source = $computer.stage; Receipt = $computer.receipt}
        Check ((Test-Path -LiteralPath $computer.stage) -and !@(Get-ChildItem -LiteralPath $computer.stage -Force).Count) 'The test did not hold the emptied staged folder.'
        Invoke-Operation @{Operation = 'cleanup'; Target = $computer.target; Source = $computer.backup; Receipt = $computer.receipt}
        Check ((Read-Folder $computer.target) -ceq $whole.after -and !(Test-Path -LiteralPath $computer.receipt)) 'A held empty folder kept the installation from completing.'
    } finally { & "$env:SystemRoot\System32\taskkill.exe" /T /F /PID $worker.Id 2>&1 | Out-Null; $worker.WaitForExit(5000) | Out-Null }
    Remove-Computer $computer

    # A record emptied by a power cut: set aside when the program is whole,
    # otherwise everything stays for a person to look at.
    foreach ($content in @('', [string]::new([char]0, 600), '{"kind":"cage-inst')) {
        $computer = New-Computer 'update'
        $before = Read-Folder $computer.target
        [IO.File]::WriteAllText($computer.receipt, $content)
        Invoke-Settle $computer
        Check ((Read-Report $computer)[0] -eq 'installed' -and !(Test-Path -LiteralPath $computer.receipt) -and (Read-Folder $computer.target) -ceq $before) 'An unreadable record blocks a whole installation.'
        Check (@(Get-ChildItem -LiteralPath $computer.folder -Filter '*.json.*.bak').Count -eq 1) 'The unreadable record was not kept.'
        [IO.File]::WriteAllText($computer.receipt, $content)
        [IO.File]::Delete("$($computer.target)\resources\cage.exe")
        Check-SettleFails $computer 'unreadable' $computer.receipt 'an unreadable record of a damaged installation'
        Remove-Computer $computer
    }

    # Records that do not describe these folders change nothing.
    foreach ($edit in @(
        { param($r, $c) $r.installPath = "$($c.folder)\Other" }, { param($r, $c) $r.stagePath = "$($c.folder)\elsewhere\stage" },
        { param($r, $c) $r.stagePath = $c.target }, { param($r, $c) $r.stagePath = "$($c.target)\CageData" }, { param($r, $c) $r.backupPath = 'nsaBEEF.tmp' }, { param($r, $c) $r.kind = 'other' })) {
        $computer = New-Computer 'update'; Start-Transaction $computer 'detach'
        $record = [IO.File]::ReadAllText($computer.receipt) | ConvertFrom-Json
        & $edit $record $computer
        [IO.File]::WriteAllText($computer.receipt, ($record | ConvertTo-Json -Depth 6))
        Check-SettleFails $computer 'unclear' '' "a record with$edit"
        Remove-Computer $computer
    }

    # Another program recreates a project while it is away: both stay.
    $computer = New-Computer 'update'; Start-Transaction $computer 'move'
    Write-File "$($computer.target)\my project\work.txt" 'written meanwhile'
    Write-File "$($computer.target)\resources\new note.txt" 'also meanwhile'
    Write-File "$($computer.stage)\left here.txt" 'in the staged folder'
    Invoke-Settle $computer
    $files = @(Get-ChildItem -LiteralPath $computer.target -File -Recurse | ForEach-Object { [IO.File]::ReadAllText($_.FullName) })
    foreach ($content in @('project', 'written meanwhile', 'also meanwhile', 'in the staged folder', 'launcher old', 'backend old')) { Check ($files -ccontains $content) "Settling lost a file: $content" }
    Check ([IO.File]::ReadAllText("$($computer.target)\my project\work.txt") -eq 'project') 'A file written meanwhile took the place of the original.'
    Check-Settled $computer 'files written meanwhile' 'previous'
    Remove-Computer $computer

    # Files of the new version did not reach the disk. The previous one is
    # whole: back to it. It is not: the report asks for a new installation.
    foreach ($previousWhole in @($true, $false)) {
        $computer = New-Computer 'update'; Start-Transaction $computer 'attach'
        [IO.File]::WriteAllText("$($computer.target)\resources\cage.exe", '')
        if (!$previousWhole) { [IO.File]::Delete("$($computer.backup)\LICENSE.txt") }
        Invoke-Settle $computer
        $report = Read-Report $computer
        if ($previousWhole) {
            Check ($report[0] -eq 'previous' -and [IO.File]::ReadAllText("$($computer.target)\resources\cage.exe") -eq 'backend old') 'A damaged new version was kept over the whole previous one.'
        } else { Check ($report[0] -eq 'damaged' -and $report[1] -eq "$($computer.target)\resources/cage.exe".Replace('/', '\')) "A damaged version was reported as $($report -join ' ')" }
        Check (@(Get-ChildItem -LiteralPath $computer.target -File -Recurse | Where-Object { [IO.File]::ReadAllText($_.FullName) -ceq 'project' }).Count -eq 1) 'A damaged version cost a project.'
        Check (!(Test-Path -LiteralPath $computer.receipt)) 'A damaged version blocks the installation that would repair it.'
        Remove-Computer $computer
    }

    # A version up to 0.3.4 does not know the second name of the record. What
    # it installed since is not touched.
    $computer = New-Computer 'update'; Start-Transaction $computer 'prepare'
    [Interruption]::Arm(0)
    $null = Invoke-Interrupted 4 { Invoke-Operation @{Operation = 'detach'; Target = $computer.backup; Source = $computer.target; Receipt = $computer.receipt} }
    Check ((Test-Path -LiteralPath ($computer.receipt + '.prepared')) -and [IO.File]::ReadAllText("$($computer.target)\Cage.exe") -eq 'launcher new') 'The test does not stop right after Cage.exe was exchanged.'
    [IO.File]::WriteAllText("$($computer.target)\Cage.exe", 'launcher of a third version')
    $before = Read-Folder $computer.target
    Invoke-Settle $computer
    Check ((Read-Folder $computer.target) -ceq $before) 'An outdated record changed a later installation.'
    Check-Settled $computer 'an outdated record' 'previous'
    Remove-Computer $computer

    # Somebody deleted the staged folder in the middle.
    foreach ($until in @('detach', 'move')) {
        $computer = New-Computer 'update-plain'; Start-Transaction $computer $until
        Remove-Folder $computer.stage; [IO.Directory]::Delete($computer.stage)
        Invoke-Settle $computer
        Check-Repaired $computer 'update-plain' "the staged folder deleted after $until" $true
        Remove-Computer $computer
    }

    # A rollback whose copy of the previous version is damaged returns to the
    # version that was installed and keeps the copy.
    $computer = New-Computer 'rollback'; Start-Transaction $computer 'move'
    [IO.File]::WriteAllText("$($computer.stage)\resources\cage.exe", '')
    Invoke-Settle $computer
    Check ((Read-Folder $computer.target) -ceq (Expected-Folders 'rollback').before -and (Read-Report $computer)[0] -eq 'installed') 'A damaged restore copy replaced the installed version.'
    Check (Test-Path -LiteralPath $computer.stage) 'The restore copy was deleted without having been installed.'
    Remove-Computer $computer

    # The note of an unpacked folder deletes exactly that folder.
    $computer = New-Computer 'update'
    $note = "$($computer.folder)\note"
    foreach ($case in @(
        @{path = "$($computer.folder)\elsewhere"; name = 'another folder'}, @{path = "$($computer.folder)\elsewhere\nsa1.tmp"; name = 'a folder elsewhere'},
        @{path = $computer.stage; name = 'a folder a record needs'; record = $true}, @{path = ''; name = 'nothing'})) {
        if ($case.path) { [IO.Directory]::CreateDirectory($case.path) | Out-Null }
        if ($case.record) { [IO.File]::WriteAllText("$($computer.folder)\Other.cage-installation.json", (@{stagePath = $case.path} | ConvertTo-Json)) }
        [IO.File]::WriteAllText($note, $case.path, [Text.Encoding]::Unicode)
        Invoke-Operation @{Operation = 'discard-stage'; Target = $computer.target; Source = $note}
        Check (!(Test-Path -LiteralPath $note) -and (!$case.path -or (Test-Path -LiteralPath $case.path))) "The note deleted $($case.name)."
    }
    Remove-Computer $computer
}

try {
    $kinds = @('update', 'update-plain', 'undone', 'same-plain', 'reused', 'unlisted', 'update-plain-without-links', 'legacy', 'legacy-undone', 'rollback', 'rollback-plain', 'rollback-plain-without-links', 'first', 'first-existing-folder')
    if ($Only) { $kinds = @($kinds | Where-Object { $_ -in ($Only -split ',') }) }
    foreach ($kind in $kinds) {
        $clock = [Diagnostics.Stopwatch]::StartNew()
        [Interruption]::NoLinks = $kind -like '*-without-links'
        $changes = (Expected-Folders $kind).changes
        Check ($changes -gt 2) "The transaction has no changes to stop at: $kind"
        # These differ from the others in what they start from or in the way
        # they went back; every other change of theirs is enough.
        $step = if ($kind -in @('undone', 'unlisted', 'legacy-undone')) { 2 } else { 1 }
        for ($at = 1; $at -le $changes; $at += $step) {
            $state = "$kind stopped before change $at of $changes"
            $computer = New-Computer $kind
            $finished = Invoke-Interrupted $at { Invoke-Transaction $computer $kind }
            Check (!$finished) "Nothing was stopped: $state"
            if (!$computer.first -and $kind -notlike 'legacy*') { Check-Launcher $computer $state }
            # Settling is stopped as well, at another change each time, and
            # must still find its way.
            $again = 1 + ($at * 5) % 23
            $null = Invoke-Interrupted $again { Invoke-Settle $computer }
            $state += ", settling before change $again"
            if (!$computer.first -and $kind -notlike 'legacy*') { Check-Launcher $computer $state }
            $pending = (Test-Path -LiteralPath $computer.receipt) -or (Test-Path -LiteralPath ($computer.receipt + '.prepared'))
            Invoke-Settle $computer
            Check-Repaired $computer $kind $state $pending
            if ($at % 6 -eq 0) {
                # The next installation runs as usual.
                Write-App "$($computer.folder)\nsaF00D.tmp" 'new'
                $next = $computer.Clone(); $next.stage = "$($computer.folder)\nsaF00D.tmp"; $next.backup = "$($computer.folder)\nsaFACE.tmp"; $next.first = $false
                if (Test-Path -LiteralPath $computer.target) { Invoke-Transaction $next 'update'; Check ([IO.File]::ReadAllText($computer.target + '\Cage.exe') -eq 'launcher new') "The next update failed: $state" }
                Check-Settled $computer "$state, then updated"
            }
            Remove-Computer $computer
        }
        Write-Output ("{0}: {1} interruptions repaired in {2:0} s" -f $kind, [Math]::Ceiling($changes / $step), $clock.Elapsed.TotalSeconds)
    }
    if (!$Only -or 'states' -in ($Only -split ',')) { Test-States }
    Write-Output "Interrupted installations ($($PSVersionTable.PSEdition) $($PSVersionTable.PSVersion)): $checks checks passed."
} finally {
    Remove-Folder $root; [IO.Directory]::Delete($root)
}
