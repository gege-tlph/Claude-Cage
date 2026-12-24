#requires -Version 5.1
param([string]$HelperShell = (Get-Process -Id $PID).Path, [switch]$InstallerSmoke)
$ErrorActionPreference = 'Stop'
$helper = Join-Path $PSScriptRoot '../packaging/windows/installation-files.ps1'
$root = Join-Path ([IO.Path]::GetTempPath()) ('cage-install-files-' + [guid]::NewGuid().ToString('N'))
$checks = 0
$windows = $env:OS -eq 'Windows_NT'
function Check([bool]$Value, [string]$Message) {
    if (!$Value) { throw $Message }
    $script:checks++
}
function Write-File([string]$Path, [string]$Value) {
    [IO.Directory]::CreateDirectory((Split-Path $Path -Parent)) | Out-Null
    [IO.File]::WriteAllText($Path, $Value)
}
function New-FileLink([string]$Path, [string]$Target) {
    if ($windows) {
        & cmd.exe /c mklink $Path.Replace('/', '\') $Target.Replace('/', '\') | Out-Null
        if ($LASTEXITCODE -ne 0) { throw 'Could not create the isolated file link fixture.' }
    } else { [IO.File]::CreateSymbolicLink($Path, $Target) | Out-Null }
}
# Windows lets only an administrator or developer mode make file links. The
# checks that need one are left out elsewhere, never in the release checks.
function Test-FileLinks {
    [IO.Directory]::CreateDirectory($root) | Out-Null
    try { New-FileLink (Join-Path $root 'link-probe') 'target'; [IO.File]::Delete((Join-Path $root 'link-probe')); return $true }
    catch { if ($env:GITHUB_ACTIONS -eq 'true') { throw }; Write-Host 'SKIP: file symbolic links need an administrator or developer mode; their checks run in CI.'; return $false }
}
function Read-Link([string]$Path) {
    $entry = Get-Item -LiteralPath $Path -Force
    if ($windows) { return ([string]@($entry.Target)[0]).Replace('\', '/') }
    return $entry.LinkTarget
}
function Remove-TestTree([string]$Path) {
    foreach ($entry in Get-ChildItem -LiteralPath $Path -Force) {
        if (!$windows -and $entry.Attributes -band [IO.FileAttributes]::ReparsePoint) {
            [IO.File]::Delete($entry.FullName)
        } elseif ($entry.Attributes -band [IO.FileAttributes]::Directory) {
            if (!($entry.Attributes -band [IO.FileAttributes]::ReparsePoint)) { Remove-TestTree $entry.FullName }
            [IO.Directory]::Delete($entry.FullName)
        } else { [IO.File]::Delete($entry.FullName) }
    }
}
function App([string]$Path, [string]$Version) {
    Write-File (Join-Path $Path 'Cage.install-id') 'io.github.lee-xeo.claude-cage'
    Write-File (Join-Path $Path 'program.txt') $Version
    Write-File (Join-Path $Path 'resources/customizable.txt') ('default-' + $Version)
    Write-File (Join-Path $Path 'Uninstall.exe') ('uninstaller-' + $Version)
    $files = @(Get-ChildItem -LiteralPath $Path -File -Recurse | ForEach-Object {
        @{path = $_.FullName.Substring($Path.TrimEnd('\','/').Length + 1).Replace('\', '/'); sha256 = (Get-FileHash $_.FullName).Hash.ToLowerInvariant()}
    })
    @{version = 1; files = $files} | ConvertTo-Json -Depth 4 | Set-Content (Join-Path $Path 'Cage.install-files.json')
}
function Invoke-Helper([string[]]$Arguments, [int]$Expected = 0, [switch]$WithoutFileHash) {
    $entry = $helper
    if ($WithoutFileHash) {
        $entry = Join-Path $root 'helper-without-filehash.ps1'
        Write-File $entry @'
$ErrorActionPreference = 'Stop'
function global:Get-FileHash { throw [Management.Automation.CommandNotFoundException]::new('Get-FileHash is intentionally unavailable in this native helper fixture.') }
$remaining = @($args | Select-Object -Skip 1)
& $args[0] @remaining
'@
        $Arguments = @($helper) + $Arguments
    }
    try {
        $ErrorActionPreference = 'Continue'
        $output = & $HelperShell -NoProfile -File $entry @Arguments 2>&1 | Out-String
    } finally { $ErrorActionPreference = 'Stop' }
    if ($LASTEXITCODE -ne $Expected) { throw "Helper returned $LASTEXITCODE, expected $Expected. $output" }
}
function Prepare([string]$Old, [string]$Stage, [string]$Receipt) {
    Invoke-Helper @('-Operation','prepare','-Source',$Old,'-Target',$Stage,'-Receipt',$Receipt,'-Backup',($Old+'-backup'))
}
function Commit([string]$Old, [string]$Stage, [string]$Receipt) {
    $backup = $Old + '-backup'
    [IO.Directory]::Move($Old, $backup)
    Invoke-Helper @('-Operation','move','-Source',$backup,'-Target',$Stage,'-Receipt',$Receipt)
    [IO.Directory]::Move($Stage, $Old)
    Invoke-Helper @('-Operation','cleanup','-Source',$backup,'-Target',$Old,'-Receipt',$Receipt)
    return $backup
}
function Test-InstallerTransaction {
    if (!$windows -or $PSVersionTable.PSVersion.Major -lt 7) { throw 'The optional NSIS fixture requires PowerShell 7 on a disposable Windows user.' }
    $key = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\ClaudeCage'
    $desktop = Join-Path ([Environment]::GetFolderPath('DesktopDirectory')) 'Cage.lnk'
    $menu = Join-Path ([Environment]::GetFolderPath('Programs')) 'Cage'
    if ((Test-Path $key) -or (Test-Path -LiteralPath $desktop) -or (Test-Path -LiteralPath $menu)) { throw 'The NSIS fixture refuses an existing Cage registration or shortcuts.' }
    $runtime = $false
    foreach ($hive in @([Microsoft.Win32.RegistryHive]::LocalMachine, [Microsoft.Win32.RegistryHive]::CurrentUser)) {
        $base = [Microsoft.Win32.RegistryKey]::OpenBaseKey($hive, [Microsoft.Win32.RegistryView]::Registry32)
        $client = $base.OpenSubKey('SOFTWARE\Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}')
        try { if ($client -and [string]$client.GetValue('pv') -notin @('','0.0.0.0')) { $runtime = $true } }
        finally { if ($client) { $client.Dispose() }; $base.Dispose() }
    }
    if (!$runtime) { Write-Output 'SKIP: quick NSIS transaction needs an existing WebView2 runtime; full installer acceptance is still required.'; return }
    $scenario = Join-Path $root 'nsis-transaction'; $app = Join-Path $scenario 'payload'; $target = Join-Path $scenario 'empty target'
    $setup = Join-Path $scenario 'fixture-setup.exe'
    $reportBase = if ($env:RUNNER_TEMP) { $env:RUNNER_TEMP } else { [IO.Path]::GetTempPath() }
    $report = Join-Path $reportBase ('cage-smoke-installation-fixture-' + [guid]::NewGuid().ToString('N') + '.json')
    Write-File (Join-Path $app 'LICENSE.txt') 'Compile-only text payload; no Cage application or VM.'
    Write-File (Join-Path $app 'Cage.exe') 'fixture launcher'
    App $app 'fixture'
    $version = (Get-Content (Join-Path $PSScriptRoot '../VERSION') -Raw).Trim()
    & (Get-Command makensis.exe -ErrorAction Stop).Source /V2 /INPUTCHARSET UTF8 "/DAPP_DIR=$app" "/DVERSION=$version" "/DVERSION_NUMERIC=$(($version -split '-')[0]).0" "/DFILE_MANIFEST=$app\Cage.install-files.json" "/DOUTPUT_FILE=$setup" (Join-Path $PSScriptRoot '../packaging/windows/Cage.nsi')
    if ($LASTEXITCODE -ne 0) { throw 'The production NSIS fixture did not compile.' }
    function Run-Fixture([string]$Executable, [string[]]$Arguments, [int]$Expected = 0) {
        $process = Start-Process -FilePath $Executable -ArgumentList $Arguments -WorkingDirectory $scenario -PassThru
        try {
            # A transaction starts several Windows PowerShell helpers on older runners.
            $finished = $process.WaitForExit(120000)
            if (!$finished) { $process.Kill($true); $process.WaitForExit() }
            if (!$finished -or $process.ExitCode -ne $Expected) {
                foreach ($path in @($report, "$report.helper.json", "$report.uninstall.json", "$report.uninstall.json.helper.json")) {
                    if ((Test-Path -LiteralPath $path) -and (Get-Item -LiteralPath $path).Length -le 8192) { Write-Output ('Quick NSIS diagnostic: ' + (Get-Content -LiteralPath $path -Raw)) }
                }
                if (!$finished) { throw 'The owned NSIS fixture exceeded two minutes.' }
                throw "The NSIS fixture returned $($process.ExitCode) (expected $Expected)."
            }
        } finally { $process.Dispose() }
    }
    try {
        # WDAC or AppLocker can lock PowerShell to ConstrainedLanguage, which
        # stops installation-files.ps1 before it runs (#1266). PowerShell reads
        # the __PSLockdownPolicy debug hook from the machine environment.
        $principal = [Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()
        if ($principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
            $locked = Join-Path $scenario 'locked target'
            $lockedReport = "$report.locked.json"
            $previous = [Environment]::GetEnvironmentVariable('__PSLockdownPolicy', 'Machine')
            [Environment]::SetEnvironmentVariable('__PSLockdownPolicy', '4', 'Machine')
            try {
                $process = Start-Process -FilePath $setup -ArgumentList @('/S','/DESKTOPSHORTCUT=0','/STARTMENUSHORTCUT=0',"/DIAGNOSTICS=`"$lockedReport`"","/D=$locked") -WorkingDirectory $scenario -PassThru
                try {
                    if (!$process.WaitForExit(120000)) { $process.Kill($true); throw 'The locked-down NSIS fixture exceeded two minutes.' }
                    $lockedExit = $process.ExitCode
                } finally { $process.Dispose() }
            } finally { [Environment]::SetEnvironmentVariable('__PSLockdownPolicy', $previous, 'Machine') }
            $diagnostic = Get-Content -LiteralPath $lockedReport -Raw | ConvertFrom-Json
            Check ($lockedExit -eq 2 -and $diagnostic.phase -eq 'checking_powershell_language' -and $diagnostic.status -eq 'failed') ("NSIS did not report the PowerShell language policy before its helpers: exit $lockedExit, " + ($diagnostic | ConvertTo-Json -Compress))
            Check (!(Test-Path -LiteralPath $locked) -and !(Test-Path $key)) 'The locked-down installer changed the destination or registration.'
        } else { Write-Output 'SKIP: the ConstrainedLanguage installer check needs an elevated runner.' }
        [IO.Directory]::CreateDirectory($target) | Out-Null
        # Hold the pre-created empty target as another process's working directory
        # so RMDir leaves it in place and NSIS must attach into it (#652).
        $savedDirectory = [Environment]::CurrentDirectory
        try {
            [Environment]::CurrentDirectory = $target
            Run-Fixture $setup @('/S','/DESKTOPSHORTCUT=0','/STARTMENUSHORTCUT=0',"/DIAGNOSTICS=`"$report`"","/D=$target")
        } finally { [Environment]::CurrentDirectory = $savedDirectory }
        Check ((Get-Content (Join-Path $target 'program.txt') -Raw) -eq 'fixture') 'NSIS did not publish its text payload.'
        Check (!(Test-Path -LiteralPath ($target + '.cage-installation.json'))) 'NSIS left the first-install receipt unfinished.'
        Check ((Get-ItemProperty $key).InstallLocation -eq $target) 'NSIS registered a different fixture target.'
        # #1539: with Cage and its VMs stopped, a separate handle still holds a
        # bundled image. NSIS stops at checking_destination as before, and its
        # record names only that relative image, never the folder or a process.
        $busyImage = 'resources\runtime\qemu\qemu-system-x86_64.exe'
        $busyPath = Join-Path $target $busyImage
        Write-File $busyPath 'text stand-in held by the test process'
        $busyReport = "$report.busy.json"
        $programBefore = Get-Content (Join-Path $target 'program.txt') -Raw
        $held = [IO.File]::Open($busyPath, 'Open', 'Read', 'Read')
        try {
            $process = Start-Process -FilePath $setup -ArgumentList @('/S','/UPDATE','/DESKTOPSHORTCUT=0','/STARTMENUSHORTCUT=0',"/DIAGNOSTICS=`"$busyReport`"","/D=$target") -WorkingDirectory $scenario -PassThru
            try {
                if (!$process.WaitForExit(120000)) { $process.Kill($true); throw 'The held-image NSIS fixture exceeded two minutes.' }
                $busyExit = $process.ExitCode
            } finally { $process.Dispose() }
        } finally { $held.Dispose() }
        $busyText = Get-Content -LiteralPath $busyReport -Raw
        $busy = $busyText | ConvertFrom-Json
        Check ($busyExit -eq 2 -and $busy.phase -eq 'checking_destination' -and $busy.status -eq 'failed' -and $busy.helperExit -eq 'application_file_in_use' -and $busy.busyFile -eq $busyImage) ("NSIS did not name the held image: exit $busyExit, $busyText")
        Check (@($busy.PSObject.Properties).Count -eq 4 -and !$busyText.Contains($scenario.Replace('\', '\\'))) ('The held-image record has more than the relative image: ' + $busyText)
        Check ((Get-Content (Join-Path $target 'program.txt') -Raw) -eq $programBefore -and (Test-Path -LiteralPath $busyPath) -and !(Test-Path -LiteralPath "$target.cage-installation.json")) 'A held image did not leave the installation untouched.'
        Remove-Item -LiteralPath $busyPath -Force
        [IO.Directory]::Delete((Split-Path -Parent $busyPath))
        [IO.Directory]::Delete((Join-Path $target 'resources\runtime'))
        # The full installer must rescue apps whose old updater never starts it.
        $cancelled = Join-Path $scenario 'cancelled-stage'
        $receipt = "$target.cage-installation.json"
        Copy-Item -LiteralPath $target -Destination $cancelled -Recurse
        Prepare $target $cancelled $receipt
        $receiptHash = (Get-FileHash -LiteralPath $receipt).Hash
        Remove-Item -LiteralPath $cancelled -Recurse -Force
        Run-Fixture $setup @('/S','/UPDATE','/DESKTOPSHORTCUT=0','/STARTMENUSHORTCUT=0',"/D=$target")
        $archive = @(Get-ChildItem -LiteralPath $scenario -Filter 'empty target.cage-installation.json.*.bak')
        Check ($archive.Count -eq 1 -and (Get-FileHash -LiteralPath $archive[0].FullName).Hash -eq $receiptHash) 'Standalone installer did not recover the stranded upgrade.'
        Check (!(Test-Path -LiteralPath $receipt)) 'Standalone reinstall left future updates blocked.'
    } finally {
        if (Test-Path $key) {
            if ((Get-ItemProperty $key).InstallLocation -ne $target) { throw 'NSIS fixture registration changed owner; retained for inspection.' }
            Run-Fixture (Join-Path $target 'Uninstall.exe') @('/S',('/DIAGNOSTICS="' + $report + '.uninstall.json"'))
            # NSIS can return from its bootstrapper while the TEMP worker is
            # still running. Its helper removes the target before NSIS clears
            # registration and shortcuts, so target disappearance is not done.
            $deadline = [DateTime]::UtcNow.AddSeconds(120)
            while (((Test-Path -LiteralPath $target) -or (Test-Path $key) -or (Test-Path -LiteralPath $desktop) -or (Test-Path -LiteralPath $menu)) -and [DateTime]::UtcNow -lt $deadline) { Start-Sleep -Milliseconds 100 }
        }
    }
    $remaining = @{target = (Test-Path -LiteralPath $target); registration = (Test-Path $key); desktopShortcut = (Test-Path -LiteralPath $desktop); startMenu = (Test-Path -LiteralPath $menu)}
    if ($remaining.Values -contains $true) {
        foreach ($path in @("$report.uninstall.json", "$report.uninstall.json.helper.json")) {
            if ((Test-Path -LiteralPath $path) -and (Get-Item -LiteralPath $path).Length -le 8192) { Write-Output ('Quick NSIS uninstall diagnostic: ' + (Get-Content -LiteralPath $path -Raw)) }
        }
    }
    Check (!($remaining.Values -contains $true)) ('NSIS fixture did not finish uninstalling owned artifacts: ' + ($remaining | ConvertTo-Json -Compress))
    # A Cage folder cleaned by hand keeps CageData but has lost its
    # identity file. The installer reuses it and keeps every remaining file.
    $leftover = Join-Path $scenario 'leftover target'
    Write-File (Join-Path $leftover 'CageData/vm/disk.vhdx') 'persistent disk'
    Write-File (Join-Path $leftover 'notes.txt') 'personal notes'
    # A failed reuse rolls back and finishes its receipt, so a rerun can start.
    $held = [IO.File]::Open((Join-Path $leftover 'notes.txt'), 'Open', 'Read', 'Read')
    try { Run-Fixture $setup @('/S','/DESKTOPSHORTCUT=0','/STARTMENUSHORTCUT=0',"/DIAGNOSTICS=`"$report`"","/D=$leftover") 2 } finally { $held.Dispose() }
    Check (!(Test-Path -LiteralPath ($leftover + '.cage-installation.json'))) 'A failed reuse left its receipt and blocks the next installation.'
    Check ((Get-Content (Join-Path $leftover 'notes.txt') -Raw) -eq 'personal notes') 'A failed reuse moved or lost a personal file.'
    Check ((Get-Content (Join-Path $leftover 'CageData/vm/disk.vhdx') -Raw) -eq 'persistent disk') 'A failed reuse changed CageData.'
    Check (!(Test-Path $key) -and !(Test-Path -LiteralPath (Join-Path $leftover 'program.txt'))) 'A failed reuse published or registered the program.'
    try {
        Run-Fixture $setup @('/S','/DESKTOPSHORTCUT=0','/STARTMENUSHORTCUT=0',"/DIAGNOSTICS=`"$report`"","/D=$leftover")
        Check ((Get-Content (Join-Path $leftover 'program.txt') -Raw) -eq 'fixture') 'NSIS refused a Cage folder without its identity file.'
        Check ((Get-Content (Join-Path $leftover 'CageData/vm/disk.vhdx') -Raw) -eq 'persistent disk') 'Reusing a Cage folder changed CageData.'
        Check ((Get-Content (Join-Path $leftover 'notes.txt') -Raw) -eq 'personal notes') 'Reusing a Cage folder moved or lost a personal file.'
        Check ((Get-Content (Join-Path $leftover 'Cage.install-id') -Raw) -eq 'io.github.lee-xeo.claude-cage') 'The reused folder has no identity file.'
        Check (!(Test-Path -LiteralPath ($leftover + '.cage-installation.json'))) 'NSIS left the reuse receipt unfinished.'
        Check ((Get-ItemProperty $key).InstallLocation -eq $leftover) 'NSIS registered a different reused target.'
    } finally {
        if ((Test-Path $key) -and (Get-ItemProperty $key).InstallLocation -eq $leftover) {
            Run-Fixture (Join-Path $leftover 'Uninstall.exe') @('/S',('/DIAGNOSTICS="' + $report + '.uninstall.json"'))
            $deadline = [DateTime]::UtcNow.AddSeconds(120)
            while (((Test-Path -LiteralPath (Join-Path $leftover 'Uninstall.exe')) -or (Test-Path $key)) -and [DateTime]::UtcNow -lt $deadline) { Start-Sleep -Milliseconds 100 }
        }
    }
    Check (!(Test-Path $key) -and !(Test-Path -LiteralPath (Join-Path $leftover 'program.txt'))) 'Uninstalling the reused folder left the program or its registration.'
    Check ((Get-Content (Join-Path $leftover 'CageData/vm/disk.vhdx') -Raw) -eq 'persistent disk') 'Uninstalling the reused folder changed CageData.'
    # Another program's files still stop the installation before any change.
    $foreign = Join-Path $scenario 'foreign target'
    Write-File (Join-Path $foreign 'notes.txt') 'another program'
    Run-Fixture $setup @('/S','/DESKTOPSHORTCUT=0','/STARTMENUSHORTCUT=0',"/DIAGNOSTICS=`"$report`"","/D=$foreign") 2
    Check ((@(Get-ChildItem -LiteralPath $foreign -Force).Name -join ',') -eq 'notes.txt') 'NSIS changed a folder of another program.'
    Check (!(Test-Path $key)) 'NSIS registered a folder of another program.'
    Write-Output 'PASS: production NSIS silently installed/uninstalled its text-only fixture through PowerShell 5.1 transactions; no application or VM was started.'
}
try {
    $links = Test-FileLinks
    if ($InstallerSmoke) { Test-InstallerTransaction }
    # A payload that did not unpack (#488): the first short, else missing,
    # program file, files written of all and the free space, as ASCII JSON.
    $scenario = Join-Path $root 'unpack-report'
    $stage = Join-Path $scenario 'staged'; $manifest = Join-Path $scenario 'embedded.json'
    App $stage 'unpacked'
    $entries = @((Get-Content -LiteralPath (Join-Path $stage 'Cage.install-files.json') -Raw | ConvertFrom-Json).files | ForEach-Object {
        @{path = $_.path; sha256 = $_.sha256; size = (Get-Item -LiteralPath (Join-Path $stage $_.path)).Length}
    })
    $entries += @{path = 'resources/' + [char]0x8D44 + '.txt'; sha256 = ('0' * 64); size = 1}
    @{version = 1; files = $entries} | ConvertTo-Json -Depth 4 | Set-Content -LiteralPath $manifest -Encoding UTF8
    Write-File (Join-Path $stage 'resources/customizable.txt') 'cut'
    foreach ($expected in @(@{file = 'resources/customizable.txt'; state = 'size'; written = 3}, @{file = 'resources/' + [char]0x8D44 + '.txt'; state = 'missing'; written = 4})) {
        $report = (& $HelperShell -NoProfile -File $helper -Operation inspect-stage -Target $stage -Manifest $manifest | Out-String).Trim()
        Check ($LASTEXITCODE -eq 0 -and $report -cmatch '^[\x20-\x7e]+$') "The unpack report is not ASCII: $report"
        $value = $report | ConvertFrom-Json
        Check ($value.file -eq $expected.file -and $value.state -eq $expected.state -and $value.written -eq $expected.written -and $value.total -eq 5 -and $value.freeBytes -gt 0) "Unexpected unpack report: $report"
        Write-File (Join-Path $stage 'resources/customizable.txt') 'default-unpacked'
    }

    # A new install has no backup path or existing ownership manifest.
    $scenario = Join-Path $root 'first-install'
    $old = Join-Path $scenario 'empty-destination'; $stage = Join-Path $scenario 'staged'; $receipt = Join-Path $scenario 'receipt.json'
    [IO.Directory]::CreateDirectory($old) | Out-Null
    App $stage 'fresh'
    Invoke-Helper @('-Operation','prepare','-Source',$old,'-Target',$stage,'-Receipt',$receipt)
    $transfer = Get-Content -LiteralPath $receipt -Raw | ConvertFrom-Json
    Check (!$transfer.backupPath -and @($transfer.moves).Count -eq 0) 'First install invented a backup or personal file transfer.'
    [IO.Directory]::Delete($old); [IO.Directory]::Move($stage, $old)
    Invoke-Helper @('-Operation','complete','-Target',$old,'-Receipt',$receipt) -WithoutFileHash
    Check (!(Test-Path -LiteralPath $receipt)) 'First install did not finish its transaction.'

    # A first install into a kept empty folder (e.g. held as another process's CWD)
    # attaches staged entries directly into it without renaming over the folder.
    $scenario = Join-Path $root 'first-install-kept-empty-dir'
    $old = Join-Path $scenario 'empty-destination'; $stage = Join-Path $scenario 'staged'; $receipt = Join-Path $scenario 'receipt.json'
    [IO.Directory]::CreateDirectory($old) | Out-Null
    App $stage 'fresh-attached'
    Invoke-Helper @('-Operation','prepare','-Source',$old,'-Target',$stage,'-Receipt',$receipt)
    Invoke-Helper @('-Operation','attach','-Source',$stage,'-Target',$old)
    Check (!(Test-Path -LiteralPath $stage)) 'First-install attach left the staged folder behind.'
    Invoke-Helper @('-Operation','complete','-Target',$old,'-Receipt',$receipt) -WithoutFileHash
    Check ((Get-Content (Join-Path $old 'program.txt') -Raw) -eq 'fresh-attached') 'First-install attach did not publish the application.'
    Check (!(Test-Path -LiteralPath $receipt)) 'First-install attach did not finish its transaction.'

    # A Cage folder cleaned by hand (#832): no identity file and no ownership
    # manifest, only data and a personal file. Its update moves them into the
    # new installation, and cleanup has no old program file to verify; it once
    # expanded the empty list to @($null) and failed.
    $scenario = Join-Path $root 'reused-without-manifest'
    $old = Join-Path $scenario 'old'; $stage = Join-Path $scenario 'staged'; $receipt = Join-Path $scenario 'receipt.json'
    Write-File (Join-Path $old 'CageData/vm/disk.vhdx') 'persistent disk'
    Write-File (Join-Path $old 'notes.txt') 'personal notes'
    App $stage 'reused'
    Prepare $old $stage $receipt
    $transfer = Get-Content -LiteralPath $receipt -Raw | ConvertFrom-Json
    Check (@($transfer.files).Count -eq 0) 'A folder without a manifest claimed old program files.'
    $backup = Commit $old $stage $receipt
    Check ((Get-Content (Join-Path $old 'program.txt') -Raw) -eq 'reused') 'The reused folder did not get the new program.'
    Check ((Get-Content (Join-Path $old 'notes.txt') -Raw) -eq 'personal notes') 'Reusing a cleaned folder lost a personal file.'
    Check ((Get-Content (Join-Path $old 'CageData/vm/disk.vhdx') -Raw) -eq 'persistent disk') 'Reusing a cleaned folder lost CageData.'
    Check (!(Test-Path -LiteralPath $backup)) 'Cleanup of a folder without program files left it behind.'
    Check (!(Test-Path -LiteralPath $receipt)) 'Reusing a cleaned folder did not finish its transaction.'

    # Abandoning a failed first install removes the receipt only when neither
    # the recorded installPath nor the target holds any existing files or links.
    $scenario = Join-Path $root 'abandon-first-install'
    $missing = Join-Path $scenario 'missing'; $stage = Join-Path $scenario 'staged-missing'; $receipt = Join-Path $scenario 'missing.json'
    App $stage 'fresh'
    Invoke-Helper @('-Operation','prepare','-Source',$missing,'-Target',$stage,'-Receipt',$receipt)
    Invoke-Helper @('-Operation','abandon','-Target',$missing,'-Receipt',$receipt) -WithoutFileHash
    Check (!(Test-Path -LiteralPath $receipt)) 'Abandon left a receipt when the target did not exist.'

    $emptyTarget = Join-Path $scenario 'empty-dir'; $stage = Join-Path $scenario 'staged-empty'; $receipt = Join-Path $scenario 'empty.json'
    [IO.Directory]::CreateDirectory($emptyTarget) | Out-Null
    App $stage 'fresh'
    Invoke-Helper @('-Operation','prepare','-Source',$emptyTarget,'-Target',$stage,'-Receipt',$receipt)
    Invoke-Helper @('-Operation','abandon','-Target',$emptyTarget,'-Receipt',$receipt) -WithoutFileHash
    Check (!(Test-Path -LiteralPath $receipt)) 'Abandon left a receipt for an empty pre-created install directory.'
    Check (Test-Path -LiteralPath $emptyTarget -PathType Container) 'Abandon deleted the pre-created empty directory.'

    $nonEmpty = Join-Path $scenario 'non-empty'; $stage = Join-Path $scenario 'staged-nonempty'; $receipt = Join-Path $scenario 'nonempty.json'
    [IO.Directory]::CreateDirectory($nonEmpty) | Out-Null
    App $stage 'fresh'
    Invoke-Helper @('-Operation','prepare','-Source',$nonEmpty,'-Target',$stage,'-Receipt',$receipt)
    Write-File (Join-Path $nonEmpty '.keep') 'user data'
    Invoke-Helper @('-Operation','abandon','-Target',$nonEmpty,'-Receipt',$receipt) 1
    Check (Test-Path -LiteralPath $receipt) 'Abandon deleted a receipt when the target directory was non-empty.'
    Check ((Get-Content (Join-Path $nonEmpty '.keep') -Raw) -eq 'user data') 'Abandon changed a file in the target directory.'

    $fileTarget = Join-Path $scenario 'regular-file'; $stage = Join-Path $scenario 'staged-file'; $receipt = Join-Path $scenario 'file.json'
    App $stage 'fresh'
    Invoke-Helper @('-Operation','prepare','-Source',$fileTarget,'-Target',$stage,'-Receipt',$receipt)
    Write-File $fileTarget 'existing regular file'
    Invoke-Helper @('-Operation','abandon','-Target',$fileTarget,'-Receipt',$receipt) 1
    Check (Test-Path -LiteralPath $receipt) 'Abandon deleted a receipt when the target path was a regular file.'
    Check ((Get-Content $fileTarget -Raw) -eq 'existing regular file') 'Abandon modified an existing regular file.'

    $otherInstall = Join-Path $scenario 'other-install'; $otherEmpty = Join-Path $scenario 'other-empty'; $stage = Join-Path $scenario 'staged-other'; $receipt = Join-Path $scenario 'other.json'
    [IO.Directory]::CreateDirectory($otherInstall) | Out-Null
    [IO.Directory]::CreateDirectory($otherEmpty) | Out-Null
    App $stage 'fresh'
    Invoke-Helper @('-Operation','prepare','-Source',$otherInstall,'-Target',$stage,'-Receipt',$receipt)
    Write-File (Join-Path $otherInstall 'note.txt') 'user note'
    Invoke-Helper @('-Operation','abandon','-Target',$otherEmpty,'-Receipt',$receipt) 1
    Check (Test-Path -LiteralPath $receipt) 'Abandon deleted a receipt when installPath still held files.'

    $linkTarget = Join-Path $scenario 'link-real-empty'; $linkInstall = Join-Path $scenario 'link-install'; $stage = Join-Path $scenario 'staged-link'; $receipt = Join-Path $scenario 'link.json'
    [IO.Directory]::CreateDirectory($linkTarget) | Out-Null
    App $stage 'fresh'
    Invoke-Helper @('-Operation','prepare','-Source',$linkInstall,'-Target',$stage,'-Receipt',$receipt)
    if ($windows) {
        & cmd.exe /c mklink /J $linkInstall $linkTarget | Out-Null
        if ($LASTEXITCODE -ne 0) { throw 'Could not create the abandon link fixture.' }
    } else { [IO.Directory]::CreateSymbolicLink($linkInstall, $linkTarget) | Out-Null }
    Invoke-Helper @('-Operation','abandon','-Target',$otherEmpty,'-Receipt',$receipt) 1
    Check (Test-Path -LiteralPath $receipt) 'Abandon deleted a receipt when installPath was a link.'

    $scenario = Join-Path $root 'first-install'
    $old = Join-Path $scenario 'empty-destination'; $receipt = Join-Path $scenario 'receipt.json'
    $diagnostic = Join-Path $scenario 'diagnostic.json'
    Write-File (Join-Path $old 'Cage.install-files.json') 'invalid-private-manifest'
    Invoke-Helper @('-Operation','prepare','-Target',$old,'-Receipt',$receipt,'-Diagnostics',$diagnostic) 1
    $text = Get-Content -LiteralPath $diagnostic -Raw
    $failure = $text | ConvertFrom-Json
    Check ($failure.operation -eq 'prepare' -and $failure.phase -eq 'reading_new_manifest' -and @($failure.errors).Count -gt 0) 'Helper omitted its safe failure classification.'
    Check (!$text.Contains($root) -and !$text.Contains('invalid-private-manifest') -and !$text.Contains('message')) 'Helper diagnostic contains file paths or private error text.'

    foreach ($manifestState in @('current','missing','invalid')) {
        $scenario = Join-Path $root $manifestState
        $old = Join-Path $scenario 'installed'; $stage = Join-Path $scenario 'staged'; $receipt = Join-Path $scenario 'receipt.json'
        App $old 'old'; App $stage 'new'
        $manifest = Join-Path $old 'Cage.install-files.json'
        if ($manifestState -eq 'missing') { Remove-Item $manifest }
        if ($manifestState -eq 'invalid') { Write-File $manifest '{broken' }
        Write-File (Join-Path $old 'my-project/work.txt') 'project data'
        Write-File (Join-Path $old 'resources/customizable.txt') 'user customization'
        Write-File (Join-Path $scenario 'outside/config.txt') 'outside data'
        [IO.Directory]::CreateDirectory((Join-Path $old 'empty-project')) | Out-Null
        foreach ($file in @('state/guest-media/system.img','state/lima/instance/disk','cache/lima/image')) {
            Write-File (Join-Path $old ('CageData/' + $file)) ('persistent-' + $file)
        }
        Prepare $old $stage $receipt
        Check ((Get-Content (Join-Path $old 'program.txt') -Raw) -eq 'old') 'Preparation modified the original installation.'
        $backup = Commit $old $stage $receipt
        Check ((Get-Content (Join-Path $old 'program.txt') -Raw) -eq 'new') 'New program was overwritten by legacy files.'
        Check ((Get-Content (Join-Path $old 'my-project/work.txt') -Raw) -eq 'project data') 'Project data was lost.'
        Check ((Get-Content (Join-Path $scenario 'outside/config.txt') -Raw) -eq 'outside data') 'External profile was modified.'
        Check (Test-Path (Join-Path $old 'empty-project') -PathType Container) 'Empty project directory was lost.'
        $copies = @(Get-ChildItem (Join-Path $old 'Cage-preserved-files') -File -Recurse | Where-Object { (Get-Content $_.FullName -Raw) -eq 'user customization' })
        Check ($copies.Count -eq 1) 'Modified same-name program content was not retained exactly once.'
        Check (!(Test-Path $backup)) 'Completed transfer left a full old application copy.'
        foreach ($file in @('state/guest-media/system.img','state/lima/instance/disk','cache/lima/image')) {
            Check ((Get-Content (Join-Path $old ('CageData/' + $file)) -Raw) -eq ('persistent-' + $file)) 'Update changed CageData.'
        }
        $embedded = Join-Path $scenario 'embedded.json'
        Copy-Item (Join-Path $old 'Cage.install-files.json') $embedded
        Write-File (Join-Path $old 'resources/customizable.txt') 'new customization'
        Invoke-Helper @('-Operation','uninstall','-Target',$old,'-Manifest',$embedded)
        Check (!(Test-Path (Join-Path $old 'program.txt'))) 'Uninstaller retained an unchanged program file.'
        Check ((Get-Content (Join-Path $old 'my-project/work.txt') -Raw) -eq 'project data') 'Uninstall deleted a project.'
        Check ((Get-Content (Join-Path $old 'resources/customizable.txt') -Raw) -eq 'new customization') 'Uninstall deleted a modified program file.'
        Check (Test-Path (Join-Path $old 'empty-project') -PathType Container) 'Uninstall deleted an unknown empty project.'
        Check (Test-Path (Join-Path $old 'Cage.install-id')) 'Retained data directory cannot be recognized on reinstall.'
        foreach ($file in @('state/guest-media/system.img','state/lima/instance/disk','cache/lima/image')) {
            Check ((Get-Content (Join-Path $old ('CageData/' + $file)) -Raw) -eq ('persistent-' + $file)) 'Uninstall changed CageData.'
        }
        App $stage 'reinstalled'
        Prepare $old $stage $receipt
        $null = Commit $old $stage $receipt
        Check ((Get-Content (Join-Path $old 'my-project/work.txt') -Raw) -eq 'project data') 'Reinstall after uninstall lost the project.'
        foreach ($file in @('state/guest-media/system.img','state/lima/instance/disk','cache/lima/image')) {
            Check ((Get-Content (Join-Path $old ('CageData/' + $file)) -Raw) -eq ('persistent-' + $file)) 'Reinstall changed CageData.'
        }
    }
    $scenario = Join-Path $root 'concurrent'
    $old = Join-Path $scenario 'installed'; $stage = Join-Path $scenario 'staged'; $receipt = Join-Path $scenario 'receipt.json'
    App $old 'old'; App $stage 'new'
    Write-File (Join-Path $old 'project.txt') 'first'
    Prepare $old $stage $receipt
    Write-File (Join-Path $old 'project.txt') 'late edit'
    Write-File (Join-Path $old 'new-project.txt') 'created during install'
    [IO.Directory]::CreateDirectory((Join-Path $old 'late-empty-project')) | Out-Null
    $null = Commit $old $stage $receipt
    $late = @(Get-ChildItem (Join-Path $old 'Cage-preserved-files') -File -Recurse)
    Check ((Get-Content (Join-Path $old 'project.txt') -Raw) -eq 'late edit') 'Concurrent edit was deleted.'
    Check (@($late | Where-Object { (Get-Content $_.FullName -Raw) -eq 'created during install' }).Count -eq 1) 'Concurrent new file was deleted.'
    Check (@(Get-ChildItem (Join-Path $old 'Cage-preserved-files') -Directory -Recurse | Where-Object Name -eq 'late-empty-project').Count -eq 1) 'Concurrent empty project was deleted.'
    $scenario = Join-Path $root 'rollback'
    $old = Join-Path $scenario 'installed'; $stage = Join-Path $scenario 'staged'; $receipt = Join-Path $scenario 'receipt.json'
    App $old 'old'; App $stage 'new'
    Write-File (Join-Path $old 'project.txt') 'rollback project'
    Write-File (Join-Path $old 'CageData/state/lima/disk') 'rollback disk'
    Prepare $old $stage $receipt
    $backup = $old + '-backup'
    [IO.Directory]::Move($old, $backup)
    Remove-Item -LiteralPath $stage -Recurse
    try { [IO.Directory]::Move($stage, $old); throw 'Expected the missing stage to fail.' }
    catch [IO.DirectoryNotFoundException] { [IO.Directory]::Move($backup, $old) }
    Invoke-Helper @('-Operation','complete','-Target',$old,'-Receipt',$receipt)
    Check ((Get-Content (Join-Path $old 'project.txt') -Raw) -eq 'rollback project') 'Failed replacement lost the original project.'
    Check ((Get-Content (Join-Path $old 'program.txt') -Raw) -eq 'old') 'Failed replacement changed the original program.'
    Check ((Get-Content (Join-Path $old 'CageData/state/lima/disk') -Raw) -eq 'rollback disk') 'Failed replacement changed CageData.'
    $stage = Join-Path $scenario 'staged-again'; App $stage 'new'
    $locked = [IO.File]::Open((Join-Path $old 'program.txt'), 'Open', 'ReadWrite', 'None')
    try { Invoke-Helper @('-Operation','prepare','-Source',$old,'-Target',$stage,'-Receipt',$receipt) 1 }
    finally { $locked.Dispose() }
    Check ((Get-Content (Join-Path $old 'project.txt') -Raw) -eq 'rollback project') 'Failed preparation changed a locked project.'
    $fresh = Join-Path $root 'fresh'; App $fresh 'fresh'
    $embedded = Join-Path $root 'fresh-embedded.json'; Copy-Item (Join-Path $fresh 'Cage.install-files.json') $embedded
    Invoke-Helper @('-Operation','uninstall','-Target',$fresh,'-Manifest',$embedded)
    Check (!(Test-Path $fresh)) 'An unmodified installation was not fully removed.'
    $scenario = Join-Path $root 'links'
    $old = Join-Path $scenario 'installed'; $stage = Join-Path $scenario 'staged'; $receipt = Join-Path $scenario 'receipt.json'
    App $old 'old'; App $stage 'new'
    Write-File (Join-Path $scenario 'outside/target.txt') 'external link target'
    [IO.Directory]::CreateDirectory((Join-Path $old 'my-project')) | Out-Null
    if ($links) {
        New-FileLink (Join-Path $old 'my-project/relative.txt') '../../outside/target.txt'
        New-FileLink (Join-Path $old 'my-project/missing.txt') 'missing-target'
    }
    $junction = Join-Path $old 'my-project/junction'
    if ($windows) {
        & cmd.exe /c mklink /J $junction (Join-Path $scenario 'outside') | Out-Null
        if ($LASTEXITCODE -ne 0) { throw 'Could not create the isolated junction fixture.' }
    } else { [IO.Directory]::CreateSymbolicLink($junction, (Join-Path $scenario 'outside')) | Out-Null }
    Prepare $old $stage $receipt
    $null = Commit $old $stage $receipt
    if ($links) {
        Check ((Read-Link (Join-Path $old 'my-project/relative.txt')) -eq '../../outside/target.txt') 'Relative symlink text changed during installation.'
        Check ((Get-Content (Join-Path $old 'my-project/relative.txt') -Raw) -eq 'external link target') 'Relative symlink no longer reaches its target.'
        Check ((Read-Link (Join-Path $old 'my-project/missing.txt')) -eq 'missing-target') 'Dangling symlink was lost.'
    }
    Check ((Get-Content (Join-Path $junction 'target.txt') -Raw) -eq 'external link target') 'Directory link was not retained.'
    $embedded = Join-Path $scenario 'embedded.json'; Copy-Item (Join-Path $old 'Cage.install-files.json') $embedded
    Invoke-Helper @('-Operation','uninstall','-Target',$old,'-Manifest',$embedded)
    Check ((Get-Content (Join-Path $scenario 'outside/target.txt') -Raw) -eq 'external link target') 'Uninstall changed an external link target.'
    if ($links) { Check ((Read-Link (Join-Path $old 'my-project/relative.txt')) -eq '../../outside/target.txt') 'Uninstall removed a project link.' }
    $scenario = Join-Path $root 'linked-program-directory'
    $old = Join-Path $scenario 'installed'; App $old 'old'
    $embedded = Join-Path $scenario 'embedded.json'; Copy-Item (Join-Path $old 'Cage.install-files.json') $embedded
    Write-File (Join-Path $scenario 'outside/customizable.txt') 'default-old'
    Remove-Item (Join-Path $old 'resources') -Recurse
    if ($windows) {
        & cmd.exe /c mklink /J (Join-Path $old 'resources') (Join-Path $scenario 'outside') | Out-Null
        if ($LASTEXITCODE -ne 0) { throw 'Could not create the isolated junction fixture.' }
    } else { [IO.Directory]::CreateSymbolicLink((Join-Path $old 'resources'), (Join-Path $scenario 'outside')) | Out-Null }
    Invoke-Helper @('-Operation','uninstall','-Target',$old,'-Manifest',$embedded)
    Check ((Get-Content (Join-Path $scenario 'outside/customizable.txt') -Raw) -eq 'default-old') 'Uninstall followed a replaced program directory link.'
    Check ([bool]((Get-Item (Join-Path $old 'resources') -Force).Attributes -band [IO.FileAttributes]::ReparsePoint)) 'Uninstall removed a user directory link.'
    $scenario = Join-Path $root 'linked-installation-root'
    $actual = Join-Path $scenario 'actual'; $old = Join-Path $scenario 'installed'; $stage = Join-Path $scenario 'staged'; $receipt = Join-Path $scenario 'receipt.json'
    App $actual 'old'; App $stage 'new'
    Write-File (Join-Path $actual 'my-project/work.txt') 'external installation project'
    if ($windows) {
        & cmd.exe /c mklink /J $old $actual | Out-Null
        if ($LASTEXITCODE -ne 0) { throw 'Could not create the isolated installation junction.' }
    } else { [IO.Directory]::CreateSymbolicLink($old, $actual) | Out-Null }
    Invoke-Helper @('-Operation','prepare','-Source',$old,'-Target',$stage,'-Receipt',$receipt) 1
    Check ((Get-Content (Join-Path $actual 'my-project/work.txt') -Raw) -eq 'external installation project') 'Preparation followed the installation root link and changed its target.'
    Check (!(Test-Path $receipt)) 'Preparation published a transaction for a redirected installation root.'
    $scenario = Join-Path $root 'move-rollback'
    $old = Join-Path $scenario 'installed'; $stage = Join-Path $scenario 'staged'; $receipt = Join-Path $scenario 'receipt.json'
    App $old 'old'; App $stage 'new'
    Write-File (Join-Path $old 'first-project/work.txt') 'first user project'
    Write-File (Join-Path $old 'second-project/work.txt') 'second user project'
    if ($links) { New-FileLink (Join-Path $old 'first-project/link.txt') 'work.txt' }
    Prepare $old $stage $receipt
    $moves = @((Get-Content $receipt -Raw | ConvertFrom-Json).moves)
    $backup = $old + '-backup'; [IO.Directory]::Move($old, $backup)
    [IO.Directory]::CreateDirectory((Join-Path $stage $moves[-1].destination)) | Out-Null
    Invoke-Helper @('-Operation','move','-Source',$backup,'-Target',$stage,'-Receipt',$receipt) 1
    Invoke-Helper @('-Operation','restore','-Source',$stage,'-Target',$backup,'-Receipt',$receipt)
    [IO.Directory]::Move($backup, $old)
    Check ((Get-Content (Join-Path $old 'first-project/work.txt') -Raw) -eq 'first user project') 'Rollback missed an already moved project.'
    Check ((Get-Content (Join-Path $old 'second-project/work.txt') -Raw) -eq 'second user project') 'Rollback changed the project whose move failed.'
    if ($links) { Check ((Read-Link (Join-Path $old 'first-project/link.txt')) -eq 'work.txt') 'Rollback changed a relative project link.' }
    $scenario = Join-Path $root 'type-conflicts'
    $old = Join-Path $scenario 'installed'; $stage = Join-Path $scenario 'staged'; $receipt = Join-Path $scenario 'receipt.json'
    App $old 'old'; App $stage 'new'
    Remove-Item (Join-Path $old 'Cage.install-files.json')
    Write-File (Join-Path $old 'obsolete.dll') 'obsolete library'
    Write-File (Join-Path $old 'resources/new-tool/data.txt') 'user directory'
    Write-File (Join-Path $stage 'resources/new-tool') 'new program file'
    Prepare $old $stage $receipt
    $null = Commit $old $stage $receipt
    Check (!(Test-Path (Join-Path $old 'obsolete.dll'))) 'Legacy unknown DLL remained in the new application loader path.'
    Check ((Get-Content (Join-Path $old 'resources/new-tool') -Raw) -eq 'new program file') 'A user directory replaced a new program file.'
    $retained = @(Get-ChildItem (Join-Path $old 'Cage-preserved-files') -File -Recurse)
    Check (@($retained | Where-Object { (Get-Content $_.FullName -Raw) -eq 'obsolete library' }).Count -eq 1) 'Legacy DLL bytes were lost.'
    Check (@($retained | Where-Object { (Get-Content $_.FullName -Raw) -eq 'user directory' }).Count -eq 1) 'Conflicting user directory was lost.'
    # A program folder copied back from a backup medium can be read-only.
    if ($windows) {
        $scenario = Join-Path $root 'read-only'
        $old = Join-Path $scenario 'installed'; $stage = Join-Path $scenario 'staged'; $receipt = Join-Path $scenario 'receipt.json'
        App $old 'old'; App $stage 'new'
        Write-File (Join-Path $old 'my-project/work.txt') 'read-only work'
        foreach ($path in 'program.txt', 'resources/customizable.txt', 'my-project/work.txt', 'resources') { [IO.File]::SetAttributes((Join-Path $old $path), 'ReadOnly') }
        Prepare $old $stage $receipt
        $backup = Commit $old $stage $receipt
        Check (!(Test-Path -LiteralPath $backup)) 'Read-only program files of the previous version were left behind.'
        Check ((Get-Content (Join-Path $old 'program.txt') -Raw) -eq 'new') 'A read-only program file was not updated.'
        Check ((Get-Content (Join-Path $old 'my-project/work.txt') -Raw) -eq 'read-only work') 'A read-only personal file was lost.'
        [IO.File]::SetAttributes((Join-Path $old 'program.txt'), 'ReadOnly')
        Invoke-Helper @('-Operation','uninstall','-Target',$old,'-Manifest',(Join-Path $old 'Cage.install-files.json'))
        Check (!(Test-Path -LiteralPath (Join-Path $old 'program.txt'))) 'Uninstalling left a read-only program file.'
        Check ((Get-Content (Join-Path $old 'my-project/work.txt') -Raw) -eq 'read-only work') 'Uninstalling took a read-only personal file.'
        [IO.File]::SetAttributes((Join-Path $old 'my-project/work.txt'), 'Normal')
    }
    # An exchange that stops, by the installer's own steps, and what repairs it.
    function Programs([string]$Path, [string]$Version) {
        foreach ($name in 'Cage.exe', 'resources/cage.exe', 'README.txt') { Write-File (Join-Path $Path $name) ($name + ' ' + $Version) }
        App $Path $Version
    }
    function Exchange([string]$Name, [int]$Steps, [scriptblock]$Before) {
        $at = Join-Path $root ('exchange-' + $Name)
        $e = @{old = (Join-Path $at 'installed'); stage = (Join-Path $at 'nsaC0DE.tmp'); backup = (Join-Path $at 'nsbBEEF.tmp'); report = (Join-Path $at 'report.txt')}
        $e.receipt = $e.old + '.cage-installation.json'
        Programs $e.old 'old'; Programs $e.stage 'new'
        Write-File (Join-Path $e.old 'notes.txt') 'my notes'
        $all = @(@('prepare','-Source',$e.old,'-Target',$e.stage,'-Backup',$e.backup,'-Receipt',$e.receipt,'-KeepInPlace','CageData','-Deferred'), @('detach','-Source',$e.old,'-Target',$e.backup,'-Receipt',$e.receipt),
            @('move','-Source',$e.backup,'-Target',$e.stage,'-Receipt',$e.receipt), @('attach','-Source',$e.stage,'-Target',$e.old), @('cleanup','-Source',$e.backup,'-Target',$e.old,'-Receipt',$e.receipt))
        for ($step = 0; $step -lt $Steps; $step++) {
            if ($Before -and $step -eq $Steps - 1) { & $Before $e; Invoke-Helper (@('-Operation') + $all[$step]) 3 } else { Invoke-Helper (@('-Operation') + $all[$step]) }
        }
        return $e
    }
    function Settle($e, [string[]]$More) {
        Invoke-Helper (@('-Operation','settle','-Target',$e.old,'-Receipt',$e.receipt,'-ReportFile',$e.report) + $More)
        $outcome = [IO.File]::ReadAllLines($e.report, [Text.Encoding]::Unicode)[0]
        [IO.File]::Delete($e.report)
        return $outcome
    }
    if ($windows) {
        # Security software takes a program of the new version away: before
        # the previous version is gone for good, the installer stops (3).
        foreach ($taken in 'Cage.exe', 'resources/cage.exe') {
            foreach ($stop in 1, 2, 5) {
                $e = Exchange ($taken.Replace('/', '-') + $stop) $stop { param($e) [IO.File]::Delete((Join-Path $(if ($stop -eq 5) { $e.old } else { $e.stage }) $taken)) }
                if ($stop -gt 1) { Check ((Settle $e @('-Direction','back')) -eq 'previous') ('The previous version did not come back without the new ' + $taken + ' at step ' + $stop) }
                Check ((Get-Content (Join-Path $e.old $taken) -Raw) -eq ($taken + ' old')) ('The previous ' + $taken + ' was lost at step ' + $stop)
                Check ((Get-Content (Join-Path $e.old 'notes.txt') -Raw) -eq 'my notes') 'A personal file was lost with a program of the new version.'
            }
        }
        # Once the previous version is being deleted there is no way back: a
        # missing file that no start needs does not keep the App closed.
        $e = Exchange 'cleaning' 4
        $record = Get-Content -LiteralPath $e.receipt -Raw -Encoding UTF8 | ConvertFrom-Json
        $record | Add-Member -NotePropertyName phase -NotePropertyValue 'cleaning'
        [IO.File]::WriteAllText($e.receipt, ($record | ConvertTo-Json -Depth 12))
        [IO.File]::Delete((Join-Path $e.backup 'Cage.exe')); [IO.File]::Delete((Join-Path $e.old 'README.txt'))
        Check ((Settle $e) -eq 'installed') 'A missing document keeps the new version closed.'
        Check (!(Test-Path -LiteralPath $e.backup) -and (Get-Content (Join-Path $e.old 'resources/cage.exe') -Raw) -eq 'resources/cage.exe new') 'The new version was not completed.'
        $e = Exchange 'cleaning-program' 4
        $record = Get-Content -LiteralPath $e.receipt -Raw -Encoding UTF8 | ConvertFrom-Json
        $record | Add-Member -NotePropertyName phase -NotePropertyValue 'cleaning'
        [IO.File]::WriteAllText($e.receipt, ($record | ConvertTo-Json -Depth 12))
        [IO.File]::Delete((Join-Path $e.backup 'Cage.exe')); [IO.File]::Delete((Join-Path $e.old 'resources/cage.exe'))
        Check ((Settle $e) -eq 'damaged') 'A version without its backend was completed.'
        # The user deleted the installation and the temporary folders, then
        # runs the installer.
        $e = Exchange 'deleted' 3
        foreach ($folder in $e.old, $e.stage, $e.backup) { [IO.Directory]::Delete($folder, $true) }
        Check ((Settle $e @('-Salvage')) -eq 'damaged' -and !(Test-Path -LiteralPath $e.receipt)) 'A deleted installation cannot be installed again.'
        # A personal file is a folder of the same name by now.
        $e = Exchange 'retyped' 3
        [IO.File]::Delete((Join-Path $e.stage 'notes.txt'))
        Write-File (Join-Path $e.stage 'notes.txt/inside.txt') 'inside'
        Check ((Settle $e) -eq 'previous') 'A file that became a folder stopped the repair.'
        Check ((Get-Content (Join-Path $e.old 'notes.txt/inside.txt') -Raw) -eq 'inside') 'The folder in place of a file was lost.'
    }
    # Packaged Windows installations keep their default storage in CageData.
    # A registered VM may hold its disk open; the update must neither move
    # nor wait for it, and the installation folder itself stays (#108).
    $scenario = Join-Path $root 'kept-data'
    $old = Join-Path $scenario 'installed'; $stage = Join-Path $scenario 'staged'; $receipt = Join-Path $scenario 'receipt.json'
    $backup = $old + '-backup'
    App $old 'old'; App $stage 'new'
    Write-File (Join-Path $old 'CageData/vm/disk.vhdx') 'persistent disk'
    Write-File (Join-Path $old 'my-project/work.txt') 'kept project'
    $disk = [IO.File]::Open((Join-Path $old 'CageData/vm/disk.vhdx'), 'Open', 'Read', 'Read')
    try {
        Invoke-Helper @('-Operation','prepare','-Source',$old,'-Target',$stage,'-Receipt',$receipt,'-Backup',$backup,'-KeepInPlace','CageData')
        Check (!(@((Get-Content $receipt -Raw | ConvertFrom-Json).moves) | Where-Object { $_.path -like 'CageData*' })) 'Preparation scheduled the kept data folder for a move.'
        Invoke-Helper @('-Operation','detach','-Source',$old,'-Target',$backup,'-Receipt',$receipt)
        Check ((@(Get-ChildItem -LiteralPath $old -Force).Name -join ',') -eq 'CageData') 'Detaching left program entries or moved the kept data folder.'
        Invoke-Helper @('-Operation','move','-Source',$backup,'-Target',$stage,'-Receipt',$receipt)
        Invoke-Helper @('-Operation','attach','-Source',$stage,'-Target',$old,'-Receipt',$receipt)
        Check (!(Test-Path -LiteralPath $stage)) 'Attaching left the staged folder behind.'
        Invoke-Helper @('-Operation','cleanup','-Source',$backup,'-Target',$old,'-Receipt',$receipt)
    } finally { $disk.Dispose() }
    Check ((Get-Content (Join-Path $old 'program.txt') -Raw) -eq 'new') 'The kept-data update did not publish the new program.'
    Check ((Get-Content (Join-Path $old 'CageData/vm/disk.vhdx') -Raw) -eq 'persistent disk') 'The kept data changed.'
    Check ((Get-Content (Join-Path $old 'my-project/work.txt') -Raw) -eq 'kept project') 'The kept-data update lost a project.'
    Check (!(Test-Path -LiteralPath $backup) -and !(Test-Path -LiteralPath $receipt)) 'The kept-data update left its backup or receipt.'
    if ($windows) {
        # An open program file blocks detaching; every moved entry returns and
        # the diagnostic names only the kind of entry, never its path.
        $scenario = Join-Path $root 'detach-rollback'
        $old = Join-Path $scenario 'installed'; $stage = Join-Path $scenario 'staged'; $receipt = Join-Path $scenario 'receipt.json'
        $backup = $old + '-backup'; $diagnostic = Join-Path $scenario 'detach.json'
        App $old 'old'; App $stage 'new'
        Write-File (Join-Path $old 'CageData/vm/disk.vhdx') 'persistent disk'
        Write-File (Join-Path $old 'my-project/work.txt') 'kept project'
        $before = @(Get-ChildItem -LiteralPath $old -Force).Name -join ','
        Invoke-Helper @('-Operation','prepare','-Source',$old,'-Target',$stage,'-Receipt',$receipt,'-Backup',$backup,'-KeepInPlace','CageData')
        $held = [IO.File]::Open((Join-Path $old 'program.txt'), 'Open', 'Read', 'Read')
        try { Invoke-Helper @('-Operation','detach','-Source',$old,'-Target',$backup,'-Receipt',$receipt,'-Diagnostics',$diagnostic) 1 }
        finally { $held.Dispose() }
        Check ((@(Get-ChildItem -LiteralPath $old -Force).Name -join ',') -eq $before) 'A failed detach did not return every moved entry.'
        Check (!(Test-Path -LiteralPath $backup)) 'A failed detach left an empty backup folder.'
        $text = Get-Content -LiteralPath $diagnostic -Raw
        $failure = $text | ConvertFrom-Json
        Check ($failure.operation -eq 'detach' -and $failure.blocked -eq 'program') 'The detach diagnostic did not classify the blocking entry.'
        Check (!$text.Contains($root) -and !$text.Contains('program.txt')) 'The detach diagnostic contains file paths.'
        Invoke-Helper @('-Operation','complete','-Target',$old,'-Receipt',$receipt)
        Check (!(Test-Path -LiteralPath $receipt)) 'Completing a failed detach left its receipt.'

        # The in-app updater's rollback whose detach failed (customer report,
        # 0.2.2): the installation is the new version as before, the previous
        # App sits in <installation>.restore-<id>, and the receipt stopped
        # every later installation. The installer archives exactly that one.
        $scenario = Join-Path $root 'heal-unmoved-rollback'
        $old = Join-Path $scenario 'Cage'; $id = [guid]::NewGuid().ToString()
        $restore = $old + '.restore-' + $id; $failed = $old + '.failed-' + $id; $receipt = $old + '.cage-installation.json'
        App $old 'candidate'; App $restore 'previous'
        Write-File (Join-Path $old 'CageData/vm/disk.vhdx') 'persistent disk'
        Write-File (Join-Path $old 'my-project/work.txt') 'kept project'
        $before = @(Get-ChildItem -LiteralPath $old -Force -Recurse | ForEach-Object { $_.FullName }) -join ','
        Invoke-Helper @('-Operation','prepare','-Source',$old,'-Target',$restore,'-Receipt',$receipt,'-Backup',$failed,'-LegacyTarget','-KeepInPlace','CageData')
        $held = [IO.File]::Open((Join-Path $old 'program.txt'), 'Open', 'Read', 'Read')
        try { Invoke-Helper @('-Operation','detach','-Source',$old,'-Target',$failed,'-Receipt',$receipt) 1 }
        finally { $held.Dispose() }
        Check ((Test-Path -LiteralPath $receipt) -and !(Test-Path -LiteralPath $failed)) 'The failed rollback fixture is not the reported state.'
        $original = [IO.File]::ReadAllBytes($receipt)
        $variants = @(
            @{name = 'installer'; edit = { param($t) $t.stagePath = (Join-Path $scenario 'nsA1B2.tmp') }},
            @{name = 'moved'; edit = { param($t) $t.moves = @(@{path = 'my-project'; destination = 'my-project'; directory = $true; state = 'moved'}) }},
            @{name = 'other'; edit = { param($t) $t.installPath = (Join-Path $scenario 'Other') }}
        )
        foreach ($variant in $variants) {
            $transfer = [Text.Encoding]::UTF8.GetString($original).TrimStart([char]0xFEFF) | ConvertFrom-Json
            & $variant.edit $transfer
            $transfer | ConvertTo-Json -Depth 6 | Set-Content -LiteralPath $receipt -Encoding UTF8
            Invoke-Helper @('-Operation','heal','-Target',$old,'-Receipt',$receipt) 1
            Check (Test-Path -LiteralPath $receipt) ('Healing dropped a receipt it must keep: ' + $variant.name)
        }
        [IO.File]::WriteAllBytes($receipt, $original)
        [IO.Directory]::CreateDirectory($failed) | Out-Null
        Write-File (Join-Path $failed 'program.txt') 'moved away'
        Invoke-Helper @('-Operation','heal','-Target',$old,'-Receipt',$receipt) 1
        Check (Test-Path -LiteralPath $receipt) 'Healing dropped a receipt whose backup folder holds files.'
        Remove-TestTree $failed; [IO.Directory]::Delete($failed)
        Invoke-Helper @('-Operation','heal','-Target',$old,'-Receipt',$receipt)
        $archived = @(Get-ChildItem -LiteralPath $scenario -File -Filter 'Cage.cage-installation-archived-*.json')
        Check (!(Test-Path -LiteralPath $receipt) -and $archived.Count -eq 1) 'Healing did not archive the unmoved rollback receipt.'
        Check ([Convert]::ToBase64String([IO.File]::ReadAllBytes($archived[0].FullName)) -eq [Convert]::ToBase64String($original)) 'The archived receipt changed.'
        Check ((@(Get-ChildItem -LiteralPath $old -Force -Recurse | ForEach-Object { $_.FullName }) -join ',') -eq $before) 'Healing changed the installation.'
        Check ((Get-Content (Join-Path $restore 'program.txt') -Raw) -eq 'previous') 'Healing removed the restore copy.'

        # A Cage window opened during an in-app update runs the previous
        # version (customer report, 0.2.2): the installer closes exactly the
        # Cage.exe of the installation folder, never another one by name.
        $scenario = Join-Path $root 'close-reopened-app'
        $installed = Join-Path $scenario 'Cage'; $elsewhere = Join-Path $scenario 'Other'
        [IO.Directory]::CreateDirectory($installed) | Out-Null; [IO.Directory]::CreateDirectory($elsewhere) | Out-Null
        Copy-Item (Join-Path $env:SystemRoot 'System32\PING.EXE') (Join-Path $installed 'Cage.exe')
        Copy-Item (Join-Path $env:SystemRoot 'System32\PING.EXE') (Join-Path $elsewhere 'Cage.exe')
        $reopened = Start-Process (Join-Path $installed 'Cage.exe') -ArgumentList '-n', '120', '127.0.0.1' -WindowStyle Hidden -PassThru
        $other = Start-Process (Join-Path $elsewhere 'Cage.exe') -ArgumentList '-n', '120', '127.0.0.1' -WindowStyle Hidden -PassThru
        try {
            Invoke-Helper @('-Operation','close-app','-Target',$installed)
            Check ($reopened.WaitForExit(10000)) 'The Cage window of the installation folder kept running.'
            Check (!$other.HasExited) 'Closing the reopened window closed a Cage.exe outside the installation folder.'
            Invoke-Helper @('-Operation','close-app','-Target',$installed)
        } finally {
            foreach ($process in $reopened, $other) { if (!$process.HasExited) { $process.Kill(); $process.WaitForExit(5000) | Out-Null } }
        }
        # #1208: verify a legacy stranded receipt without changing it, even
        # on success. A changed old file or remaining recovery data blocks
        # manual archival. Use the actual receipt written by prepare.
        $scenario = Join-Path $root 'stranded-receipt'
        $old = Join-Path $scenario 'Cage'; $stage = Join-Path $scenario 'stage'
        $receipt = "$old.cage-installation.json"; $backup = "$old-backup"
        App $old 'old'; App $stage 'new'
        foreach ($appRoot in @($old, $stage)) {
            Copy-Item -LiteralPath (Join-Path $appRoot 'program.txt') -Destination (Join-Path $appRoot 'Cage.exe')
            $manifestPath = Join-Path $appRoot 'Cage.install-files.json'
            $manifest = Get-Content -LiteralPath $manifestPath -Raw | ConvertFrom-Json
            $manifest.files += @{path='Cage.exe'; sha256=(Get-FileHash -LiteralPath (Join-Path $appRoot 'Cage.exe')).Hash}
            $manifest | ConvertTo-Json -Depth 4 | Set-Content -LiteralPath $manifestPath -Encoding UTF8
        }
        $disk = Join-Path $scenario 'CageData/disk.img'
        Write-File $disk 'original disk'
        Invoke-Helper @('-Operation','prepare','-Source',$old,'-Target',$stage,'-Receipt',$receipt,'-Backup',$backup,'-KeepInPlace','CageData')
        $recover = @('-Operation','recover-rollback','-Target',$old)
        Invoke-Helper $recover 1 # stage still present
        $verify = @('-Operation','verify-rollback','-Target',$old)
        Invoke-Helper $verify 1 # stage still present
        [IO.Directory]::Move($stage, "$stage-retained-by-test")
        $receiptHash = (Get-FileHash -LiteralPath $receipt).Hash
        # A read-only verifier must work while a reader disallows deletion.
        $reader = [IO.File]::Open((Join-Path $old 'program.txt'), 'Open', 'Read', 'Read')
        try { Invoke-Helper $verify } finally { $reader.Dispose() }
        Check ((Get-FileHash -LiteralPath $receipt).Hash -eq $receiptHash) 'Verification modified the receipt.'
        Write-File (Join-Path $old 'program.txt') 'changed'
        Invoke-Helper $verify 1
        Check ((Get-Content -LiteralPath (Join-Path $old 'program.txt') -Raw) -eq 'changed') 'Verification overwrote a changed file.'
        Check ((Get-FileHash -LiteralPath $receipt).Hash -eq $receiptHash) 'Verification discarded evidence after a mismatch.'

        Invoke-Helper $recover 1 # changed program
        Write-File (Join-Path $old 'program.txt') 'old'
        Invoke-Helper $recover
        $archived = @(Get-ChildItem -LiteralPath $scenario -Filter 'Cage.cage-installation.json.*.bak')
        Check ($archived.Count -eq 1 -and (Get-FileHash -LiteralPath $archived[0].FullName).Hash -eq $receiptHash) 'Recovery did not archive the exact original receipt.'
        Check (!(Test-Path -LiteralPath $receipt) -and [IO.File]::ReadAllText($disk) -eq 'original disk') 'Recovery left the update blocked or changed user data.'

        # A process still running the replaced program keeps its file open:
        # cleanup can neither delete it nor move its folder. Unchanged program
        # bytes stay behind; anything else keeps the receipt until it moves.
        foreach ($withUserFile in @($false, $true)) {
            $scenario = Join-Path $root ('cleanup-running-program-' + $withUserFile)
            $old = Join-Path $scenario 'installed'; $stage = Join-Path $scenario 'staged'; $receipt = Join-Path $scenario 'receipt.json'
            $backup = $old + '-backup'
            App $old 'old'; App $stage 'new'
            Prepare $old $stage $receipt
            [IO.Directory]::Move($old, $backup)
            Invoke-Helper @('-Operation','move','-Source',$backup,'-Target',$stage,'-Receipt',$receipt)
            [IO.Directory]::Move($stage, $old)
            if ($withUserFile) { Write-File (Join-Path $backup 'late-note.txt') 'written while installing' }
            $held = [IO.File]::Open((Join-Path $backup 'program.txt'), 'Open', 'Read', 'Read')
            try { Invoke-Helper @('-Operation','cleanup','-Source',$backup,'-Target',$old,'-Receipt',$receipt) ([int]$withUserFile) }
            finally { $held.Dispose() }
            Check ((Get-Content (Join-Path $old 'program.txt') -Raw) -eq 'new') 'Cleanup of a held program file changed the new program.'
            if ($withUserFile) {
                Check (Test-Path -LiteralPath $receipt) 'Cleanup completed while a user file stayed in the old folder.'
                Check (!(Test-Path -LiteralPath (Join-Path $old 'Cage-preserved-files'))) 'Failed cleanup left an empty preserved-files folder.'
                Check ((Get-Content (Join-Path $backup 'late-note.txt') -Raw) -eq 'written while installing') 'Failed cleanup lost a user file.'
                Invoke-Helper @('-Operation','cleanup','-Source',$backup,'-Target',$old,'-Receipt',$receipt)
                $late = @(Get-ChildItem (Join-Path $old 'Cage-preserved-files') -File -Recurse | Where-Object { (Get-Content $_.FullName -Raw) -eq 'written while installing' })
                Check ($late.Count -eq 1) 'Retried cleanup did not preserve the user file.'
                Check (!(Test-Path -LiteralPath $backup)) 'Retried cleanup left the old folder.'
            } else {
                Check ((@(Get-ChildItem -LiteralPath $backup -Recurse -File).Name -join ',') -eq 'program.txt') 'Cleanup kept more than the held program file.'
                Check (!(Test-Path -LiteralPath (Join-Path $old 'Cage-preserved-files'))) 'Cleanup left an empty preserved-files folder.'
            }
            Check (!(Test-Path -LiteralPath $receipt)) 'Cleanup kept its receipt after the old folder was resolved.'
        }

        # The replaced program may also hold a file open with delete sharing.
        # Cleanup verifies and deletes it, yet it stays listed, unopenable and
        # pending deletion until that handle closes, and blocks the folder move.
        $scenario = Join-Path $root 'cleanup-pending-deletion'
        $old = Join-Path $scenario 'installed'; $stage = Join-Path $scenario 'staged'; $receipt = Join-Path $scenario 'receipt.json'
        $backup = $old + '-backup'
        App $old 'old'; App $stage 'new'
        Prepare $old $stage $receipt
        [IO.Directory]::Move($old, $backup)
        Invoke-Helper @('-Operation','move','-Source',$backup,'-Target',$stage,'-Receipt',$receipt)
        [IO.Directory]::Move($stage, $old)
        $pending = [IO.File]::Open((Join-Path $backup 'resources/customizable.txt'), 'Open', 'Read', ([IO.FileShare]::Read -bor [IO.FileShare]::Delete))
        $held = [IO.File]::Open((Join-Path $backup 'program.txt'), 'Open', 'Read', 'Read')
        try { Invoke-Helper @('-Operation','cleanup','-Source',$backup,'-Target',$old,'-Receipt',$receipt) }
        finally { $held.Dispose(); $pending.Dispose() }
        Check (!(Test-Path -LiteralPath $receipt)) 'A file pending deletion kept the cleanup receipt.'
        Check (!(Test-Path -LiteralPath (Join-Path $old 'Cage-preserved-files'))) 'Cleanup with a pending deletion left a preserved-files folder.'
        Check ((Get-Content (Join-Path $old 'resources/customizable.txt') -Raw) -eq 'default-new') 'Cleanup with a pending deletion changed the new program.'
        Check ((@(Get-ChildItem -LiteralPath $backup -Recurse -File).Name -join ',') -eq 'program.txt') 'The pending deletion did not complete once its handle closed.'
    }
    $scenario = Join-Path $root 'legacy-automatic-rollback'
    $old = Join-Path $scenario 'installed'; $stage = Join-Path $scenario 'restored'; $receipt = Join-Path $scenario 'receipt.json'
    App $stage 'old-program'
    Remove-Item (Join-Path $stage 'Cage.install-files.json')
    Write-File (Join-Path $stage 'my-project/work.txt') 'before attempted update'
    Write-File (Join-Path $stage 'personal.txt') 'old personal file'
    App $old 'failed-new-program'
    Write-File (Join-Path $old 'my-project/work.txt') 'saved while the new version was running'
    Write-File (Join-Path $old 'personal.txt') 'latest personal file'
    if ($links) { New-FileLink (Join-Path $old 'my-project/latest-link.txt') 'work.txt' }
    Invoke-Helper @('-Operation','prepare','-Source',$old,'-Target',$stage,'-Receipt',$receipt,'-Backup',($old+'-backup'),'-LegacyTarget')
    $null = Commit $old $stage $receipt
    Check ((Get-Content (Join-Path $old 'program.txt') -Raw) -eq 'old-program') 'Legacy recovery did not restore the previous program.'
    Check ((Get-Content (Join-Path $old 'my-project/work.txt') -Raw) -eq 'saved while the new version was running') 'Legacy recovery put an old project at the active path.'
    Check ((Get-Content (Join-Path $old 'personal.txt') -Raw) -eq 'latest personal file') 'Legacy recovery put an old personal file at the active path.'
    if ($links) { Check ((Read-Link (Join-Path $old 'my-project/latest-link.txt')) -eq 'work.txt') 'Legacy recovery lost the current relative link.' }
    $previousCopies = @(Get-ChildItem (Join-Path $old 'Cage-preserved-files') -File -Recurse)
    Check (@($previousCopies | Where-Object { (Get-Content $_.FullName -Raw) -eq 'before attempted update' }).Count -eq 1) 'Legacy recovery deleted the previous project version.'
    Check (@($previousCopies | Where-Object { (Get-Content $_.FullName -Raw) -eq 'old personal file' }).Count -eq 1) 'Legacy recovery deleted the previous personal-file version.'
    if ($windows -and (& $HelperShell -NoProfile -Command '$PSVersionTable.PSEdition') -eq 'Desktop') {
        # Windows PowerShell compiles the verified-deletion type with csc.exe
        # below TEMP; no ANSI code page encodes this folder name (#690). Place
        # the helper under the same non-ANSI TEMP like NSIS $PLUGINSDIR.
        $scenario = Join-Path $root 'non-ansi-temp'
        $stage = Join-Path $scenario 'installed'; $receipt = Join-Path $scenario 'receipt.json'
        $temporary = Join-Path $scenario ('temp-' + [char]::ConvertFromUtf32(0x1F600))
        $plugins = Join-Path $temporary 'plugins'
        App $stage 'new'
        [IO.Directory]::CreateDirectory($plugins) | Out-Null
        Copy-Item -LiteralPath $helper -Destination (Join-Path $plugins 'installation-files.ps1')
        Copy-Item -LiteralPath (Join-Path (Split-Path $helper -Parent) 'verified-file-deletion.cs') -Destination (Join-Path $plugins 'verified-file-deletion.cs')
        $savedTemporary = $env:TMP, $env:TEMP
        $savedDirectory = [Environment]::CurrentDirectory
        $savedHelper = $helper
        try {
            $env:TMP = $env:TEMP = $temporary
            [Environment]::CurrentDirectory = $temporary
            $helper = Join-Path $plugins 'installation-files.ps1'
            Invoke-Helper @('-Operation','prepare','-Target',$stage,'-Receipt',$receipt)
            Invoke-Helper @('-Operation','complete','-Target',$stage,'-Receipt',$receipt)
        } finally {
            $helper = $savedHelper
            [Environment]::CurrentDirectory = $savedDirectory
            $env:TMP, $env:TEMP = $savedTemporary
        }
        Check (!(Test-Path -LiteralPath $receipt)) 'A temporary folder outside the ANSI code page kept the receipt.'
    }
    if ($windows) {
        # csc.exe treats a missing LIB search path as an error even for the
        # managed-only verified-deletion type, so an unrelated SDK LIB left in
        # the installer's environment must not stop the helper (#958).
        $scenario = Join-Path $root 'missing-lib'
        $stage = Join-Path $scenario 'installed'; $receipt = Join-Path $scenario 'receipt.json'
        $missing = Join-Path $scenario 'missing-sdk\lib'
        $entry = Join-Path $scenario 'helper-keeps-lib.ps1'
        App $stage 'new'
        Write-File $entry @'
$ErrorActionPreference = 'Stop'
$expected = $env:LIB
$remaining = @($args | Select-Object -Skip 1)
& $args[0] @remaining
if ($env:LIB -ne $expected) { exit 3 }
'@
        $savedLib = $env:LIB
        try {
            $env:LIB = $missing
            foreach ($operation in @('prepare','complete')) {
                try {
                    $ErrorActionPreference = 'Continue'
                    $output = & $HelperShell -NoProfile -File $entry $helper -Operation $operation -Target $stage -Receipt $receipt 2>&1 | Out-String
                } finally { $ErrorActionPreference = 'Stop' }
                Check ($LASTEXITCODE -eq 0) "A missing LIB search path stopped $operation ($LASTEXITCODE). $output"
            }
        } finally {
            $env:LIB = $savedLib
        }
        Check (!(Test-Path -LiteralPath $receipt)) 'A missing LIB search path kept the receipt.'
    }
    if ($windows) {
        & $HelperShell -NoProfile -File (Join-Path $PSScriptRoot 'test-windows-verified-file-deletion.ps1')
        if ($LASTEXITCODE -ne 0) { throw 'Verified-handle deletion regression failed.' }
        & $HelperShell -NoProfile -File (Join-Path $PSScriptRoot 'test-windows-installation-recovery.ps1')
        if ($LASTEXITCODE -ne 0) { throw 'Interrupted installation regression failed.' }
    }
    Write-Output "Installation file ownership: $checks checks passed."
} finally {
    if (Test-Path -LiteralPath $root) { Remove-TestTree $root; [IO.Directory]::Delete($root) }
}
