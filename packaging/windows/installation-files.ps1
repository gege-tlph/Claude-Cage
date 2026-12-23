#requires -Version 5.1
[CmdletBinding()]
param(
    [Parameter(Mandatory)][ValidateSet('prepare', 'move', 'restore', 'cleanup', 'complete', 'abandon', 'uninstall', 'detach', 'attach', 'verify-rollback', 'recover-rollback', 'heal', 'settle', 'discard-stage', 'close-app', 'inspect-stage', 'verify-stage')][string]$Operation,
    [Parameter(Mandatory)][string]$Target,
    [string]$Source,
    [string]$Receipt,
    [string]$Manifest,
    [string]$Backup,
    [string]$Diagnostics,
    # Where settle writes its result, for the installer and the App: three
    # UTF-16LE lines with the outcome or cause, the path and the Win32 error.
    [string]$ReportFile,
    [switch]$LegacyTarget,
    # prepare: the record gets its second name until detach moves something.
    [switch]$Deferred,
    # settle: 'back' puts the previous application back although the new one
    # could be completed. A caller whose own step just failed asks for it.
    [ValidateSet('', 'back')][string]$Direction = '',
    # Top-level folders that stay in the installation folder during an update.
    # A VM registered on a disk inside CageData keeps its path and handles.
    [string[]]$KeepInPlace = @()
)
$ErrorActionPreference = 'Stop'
$diagnosticStep = 'initializing'
# Which kind of entry blocked a move: never its name, path or message.
$blockedEntry = $null
trap {
    $failure = $_
    if ($Diagnostics) {
        try {
          if (!(Test-Path -LiteralPath $Diagnostics)) {
            $chain = @()
            $exception = $failure.Exception
            for ($index = 0; $exception -and $index -lt 4; $index++) {
                $chain += @{type = $exception.GetType().FullName; hresult = $exception.HResult}
                $exception = $exception.InnerException
            }
            $lines = @([regex]::Matches($failure.ScriptStackTrace, ': line (\d+)') | ForEach-Object { [int]$_.Groups[1].Value })
            @{operation = $Operation; phase = $diagnosticStep; pointerSize = [IntPtr]::Size; errors = $chain; lines = $lines; category = [string]$failure.CategoryInfo.Category; blocked = $blockedEntry} | ConvertTo-Json -Depth 4 |
                Set-Content -LiteralPath $Diagnostics -Encoding UTF8
          }
        } catch { }
    }
    throw $failure
}
$manifestName = 'Cage.install-files.json'
$identityName = 'Cage.install-id'
# Shortcuts start this file, and it can repair an interrupted transaction by
# itself (desktop/windows/InstallationRecovery.cs). So it never leaves the
# installation folder: one rename puts the new one over the old one before
# anything else moves, and going back that is the last step.
$launcherName = 'Cage.exe'
# While at most Cage.exe has changed, the record of a transaction has this
# suffix. Versions up to 0.3.4 refuse every update at a record of the plain
# name and cannot repair it, but their program is still whole at that point.
$earlySuffix = '.prepared'
# The path being changed, for the report of a transaction that cannot settle.
$changing = $null

function Read-FileManifest([string]$Path) {
    $files = [Collections.Generic.Dictionary[string,string]]::new([StringComparer]::OrdinalIgnoreCase)
    if (!(Test-Path -LiteralPath $Path -PathType Leaf)) { return ,$files }
    if ((Get-Item -LiteralPath $Path -Force).Attributes -band [IO.FileAttributes]::ReparsePoint) { return ,$files }
    try {
        $value = Get-Content -LiteralPath $Path -Raw -Encoding UTF8 | ConvertFrom-Json
        if ($value.version -ne 1) { throw 'Unknown installation manifest version.' }
        foreach ($entry in $value.files) {
            if (!$entry.path -or $entry.path -match '(^/|[\\:]|(^|/)\.\.?(/|$))' -or $entry.sha256 -notmatch '^[a-fA-F0-9]{64}$' -or $files.ContainsKey($entry.path)) {
                throw 'Invalid installation manifest entry.'
            }
            $files.Add($entry.path, $entry.sha256.ToLowerInvariant())
        }
    } catch {
        # An unreadable legacy manifest grants no permission to delete files.
        $files.Clear()
    }
    return ,$files
}

function Directory-Paths([string[]]$Paths) {
    $directories = [Collections.Generic.HashSet[string]]::new([StringComparer]::OrdinalIgnoreCase)
    $null = $directories.Add('')
    foreach ($path in $Paths) {
        $parent = Split-Path $path -Parent
        while ($parent) { $null = $directories.Add($parent.Replace('\', '/')); $parent = Split-Path $parent -Parent }
    }
    return ,$directories
}

function Read-Tree([string]$Root, [string[]]$KnownPaths) {
    $entries = [Collections.Generic.List[object]]::new()
    $directories = [Collections.Generic.Queue[string]]::new()
    $neededDirectories = Directory-Paths $KnownPaths
    foreach ($path in $KnownPaths) { $null = $neededDirectories.Add($path) }
    $directories.Enqueue($Root)
    while ($directories.Count) {
        foreach ($entry in Get-ChildItem -LiteralPath $directories.Dequeue() -Force) {
            $entries.Add($entry)
            if ($entry.PSIsContainer -and !($entry.Attributes -band [IO.FileAttributes]::ReparsePoint)) {
                if ($null -eq $KnownPaths -or $neededDirectories.Contains((Relative-Path $Root $entry.FullName))) { $directories.Enqueue($entry.FullName) }
            }
        }
    }
    return $entries.ToArray()
}

function Relative-Path([string]$Root, [string]$Path) {
    return $Path.Substring($Root.TrimEnd([IO.Path]::DirectorySeparatorChar).Length + 1).Replace('\', '/')
}

function Open-ReadLocked([string]$Path) {
    return [IO.File]::Open($Path, [IO.FileMode]::Open, [IO.FileAccess]::Read, [IO.FileShare]::Read -bor [IO.FileShare]::Delete)
}

function Stream-Hash([IO.Stream]$Stream) {
    $algorithm = [Security.Cryptography.SHA256]::Create()
    try { return ([BitConverter]::ToString($algorithm.ComputeHash($Stream))).Replace('-', '').ToLowerInvariant() }
    finally { $algorithm.Dispose(); $Stream.Position = 0 }
}

# Windows PowerShell 5.1 compiles Add-Type with csc.exe, which cannot write its
# output below a temporary folder that the ANSI code page cannot encode and
# fails with "The directory name is invalid". The compile alone then uses the
# folder's 8.3 short form, or a private folder under the system temporary
# folder; the type is loaded in memory, so that folder is removed afterwards.
function Test-AnsiPath([string]$Path) {
    return [Text.Encoding]::Default.GetString([Text.Encoding]::Default.GetBytes($Path)) -eq $Path
}

function Compiler-TemporaryFolder {
    $temporary = [IO.Path]::GetTempPath()
    if ($PSVersionTable.PSEdition -ne 'Desktop' -or (Test-AnsiPath $temporary)) { return $null }
    if ($env:SystemRoot) {
        $private = Join-Path $env:SystemRoot ('Temp\cage-' + [guid]::NewGuid().ToString('N'))
        try {
            [IO.Directory]::CreateDirectory($private) | Out-Null
            return @{path = $private; created = $true}
        } catch { }
    }
    try {
        $short = (New-Object -ComObject Scripting.FileSystemObject).GetFolder($temporary).ShortPath
        if ($short -and (Test-AnsiPath $short) -and $short -notmatch '[?*]' -and [IO.Directory]::Exists($short)) {
            return @{path = $short; created = $false}
        }
    } catch { }
    return $null
}

function Initialize-VerifiedDeletion {
    if ('CageVerifiedFile' -as [type]) { return }
    # Read the C# source through .NET so csc.exe never receives a source file
    # path under a non-ANSI $PLUGINSDIR inside TEMP.
    $code = [IO.File]::ReadAllText((Join-Path $PSScriptRoot 'verified-file-deletion.cs'), [Text.Encoding]::UTF8)
    $folder = Compiler-TemporaryFolder
    $workDir = if ($env:SystemRoot -and [IO.Directory]::Exists($env:SystemRoot)) { $env:SystemRoot } elseif ($folder) { $folder.path } else { $null }
    $saved = $env:TMP, $env:TEMP, $env:LIB
    $savedDirectory = [Environment]::CurrentDirectory
    $pushed = $false
    try {
        # csc.exe treats a LIB search path that does not exist as an error;
        # this managed-only type needs no native SDK library path.
        $env:LIB = $null
        if ($folder) { $env:TMP = $env:TEMP = $folder.path }
        if ($workDir) {
            Push-Location -LiteralPath $workDir
            $pushed = $true
            [Environment]::CurrentDirectory = $workDir
        }
        Add-Type -TypeDefinition $code
    } finally {
        if ($pushed) { Pop-Location }
        [Environment]::CurrentDirectory = $savedDirectory
        $env:TMP, $env:TEMP, $env:LIB = $saved
        if ($folder -and $folder.created) {
            # A standard user cannot list the system temporary folder, so the
            # private folder is removed directly rather than with Remove-Item.
            try {
                foreach ($file in [IO.Directory]::GetFiles($folder.path)) { [IO.File]::Delete($file) }
                [IO.Directory]::Delete($folder.path)
            } catch { }
        }
    }
}

function Remove-MatchingFile([string]$Root, [string]$Relative, [string]$Hash, $Deleted) {
    $Path = Join-Path $Root $Relative
    if (!(Test-Path -LiteralPath $Path -PathType Leaf)) { return }
    if ((Get-Item -LiteralPath $Path -Force).Attributes -band [IO.FileAttributes]::ReparsePoint) { return }
    $windows = $env:OS -eq 'Windows_NT'
    if ($windows) { Initialize-VerifiedDeletion; $stream = [CageVerifiedFile]::Open($Root, $Relative) }
    else { $stream = Open-ReadLocked $Path }
    try {
        if ((Stream-Hash $stream) -eq $Hash) {
            if ($windows) { [CageVerifiedFile]::Delete($stream) } else { [IO.File]::Delete($Path) }
            if ($null -ne $Deleted) { $null = $Deleted.Add([IO.Path]::GetFullPath($Path)) }
        }
    }
    finally { $stream.Dispose() }
}

function Remove-EmptyDirectories([string]$Root, [string[]]$KnownDirectories) {
    foreach ($directory in @(Read-Tree $Root $KnownDirectories | Where-Object { $_.PSIsContainer -and !($_.Attributes -band [IO.FileAttributes]::ReparsePoint) } | Sort-Object { $_.FullName.Length } -Descending)) {
        if ((Relative-Path $Root $directory.FullName) -in $KnownDirectories -and @(Get-ChildItem -LiteralPath $directory.FullName -Force).Count -eq 0) {
            [IO.Directory]::Delete($directory.FullName)
        }
    }
}

function Preserved-Destination([string]$Relative, [bool]$Quarantine) {
    $path = Join-Path $Target $Relative
    $parent = Split-Path $path -Parent
    $conflict = $Quarantine -or (Test-Path -LiteralPath $path)
    while ($parent -ne $Target) {
        if (Test-Path -LiteralPath $parent -PathType Leaf) { $conflict = $true; break }
        $parent = Split-Path $parent -Parent
    }
    if ($conflict) { return $recovery + '/' + $Relative }
    return $Relative
}

function Program-Names([string]$Root) {
    $names = [Collections.Generic.HashSet[string]]::new([StringComparer]::OrdinalIgnoreCase)
    foreach ($path in (Read-FileManifest (Join-Path $Root $manifestName)).Keys) { $null = $names.Add(($path -split '/')[0]) }
    foreach ($name in @($manifestName, 'Uninstall.exe')) { $null = $names.Add($name) }
    return ,$names
}

function Move-Entry([string]$From, [string]$To) {
    $script:changing = $From
    $item = Get-Item -LiteralPath $From -Force
    if ($item.Attributes -band [IO.FileAttributes]::Directory) { [IO.Directory]::Move($From, $To) }
    else { [IO.File]::Move($From, $To) }
}

# Renames a file over another one in a single step. Security software can hold
# a file that was just written for a moment.
function Replace-File([string]$From, [string]$To) {
    $script:changing = $To
    if ($env:OS -ne 'Windows_NT') { [IO.File]::Move($From, $To, $true); return }
    Initialize-VerifiedDeletion
    for ($attempt = 1; ; $attempt++) {
        try { [CageVerifiedFile]::Replace($From, $To); return }
        catch { if ($attempt -ge 10 -or (Win32-Code $_) -notin @(5, 32, 33)) { throw } }
        Start-Sleep -Milliseconds 100
    }
}

# The Win32 error behind a failure, or 0.
function Win32-Code($Failure) {
    for ($exception = $Failure.Exception; $exception; $exception = $exception.InnerException) {
        if ($exception -is [ComponentModel.Win32Exception]) { return $exception.NativeErrorCode }
        if (($exception.HResult -band 0x1fff0000) -eq 0x00070000) { return ($exception.HResult -band 0xffff) }
    }
    return 0
}

function Write-Flushed([string]$Path, [byte[]]$Bytes) {
    $output = [IO.File]::Open($Path, [IO.FileMode]::CreateNew, [IO.FileAccess]::Write, [IO.FileShare]::None)
    try { $output.Write($Bytes, 0, $Bytes.Length); $output.Flush($true) } finally { $output.Dispose() }
}

# The record must never be found empty or half written after a power cut.
function Write-Record([string]$Path, $Value) {
    $script:changing = $Path
    $encoding = [Text.UTF8Encoding]::new($true)
    [byte[]]$bytes = $encoding.GetPreamble() + $encoding.GetBytes(($Value | ConvertTo-Json -Depth 6))
    $temporary = $Path + '.' + [guid]::NewGuid().ToString('N') + '.tmp'
    try {
        Write-Flushed $temporary $bytes
        Replace-File $temporary $Path
    } finally { if (Test-Path -LiteralPath $temporary) { [IO.File]::Delete($temporary) } }
}

# Windows writes unpacked files out some time later. The previous application
# goes only once the new one is on the disk, or a power cut could leave neither.
# A file that cannot be opened for writing does not stop the installation.
function Flush-Files([string]$Root, [string[]]$Paths) {
    foreach ($path in $Paths) {
        try {
            $file = [IO.File]::Open((Join-Path $Root $path), [IO.FileMode]::Open, [IO.FileAccess]::Write, ([IO.FileShare]::ReadWrite -bor [IO.FileShare]::Delete))
            try { $file.Flush($true) } finally { $file.Dispose() }
        } catch { }
    }
}

# Renaming the installation folder as a whole fails while any file below it is
# open without delete sharing, as a registered VM's disk or configuration can
# be, or while a process works in that folder. Moving its top-level entries
# one by one leaves kept folders and the folder itself in place. On failure
# every entry moved so far goes back.
function Move-TopLevel([string]$From, [string]$To, [string[]]$Keep, [switch]$RemoveEmptyTarget) {
    $entry = $null
    [IO.Directory]::CreateDirectory($To) | Out-Null
    $moved = [Collections.Generic.List[string]]::new()
    try {
        foreach ($entry in @(Get-ChildItem -LiteralPath $From -Force)) {
            if ($entry.Name -in $Keep) { continue }
            $destination = Join-Path $To $entry.Name
            if (Get-Item -LiteralPath $destination -Force -ErrorAction SilentlyContinue) { throw 'The destination already has an entry of this name.' }
            Move-Entry $entry.FullName $destination
            $moved.Add($entry.Name)
        }
        $script:blockedEntry = $null
    } catch {
        $failure = $_
        for ($index = $moved.Count - 1; $index -ge 0; $index--) {
            Move-Entry (Join-Path $To $moved[$index]) (Join-Path $From $moved[$index])
        }
        if ($RemoveEmptyTarget -and !@(Get-ChildItem -LiteralPath $To -Force).Count) { [IO.Directory]::Delete($To) }
        # Classify a failed move after restoring the source. Diagnostic work
        # must not prevent a successful move or replace its original error.
        if ($entry) {
            try {
                $names = Program-Names $From
                $script:blockedEntry = if ($names.Contains($entry.Name)) { 'program' }
                    elseif ($entry.Name -eq 'Cage-preserved-files') { 'preserved' }
                    elseif ($entry.Attributes -band [IO.FileAttributes]::ReparsePoint) { 'link' }
                    else { 'personal' }
            } catch { $script:blockedEntry = 'unknown' }
        }
        throw $failure
    }
}

# The record of the pending transaction, under the name it has now.
function Read-Transfer {
    $script:recordPath = $Receipt
    if (!(Test-Path -LiteralPath $Receipt) -and (Test-Path -LiteralPath ($Receipt + $earlySuffix))) { $script:recordPath = $Receipt + $earlySuffix }
    return (Get-Content -LiteralPath $script:recordPath -Raw -Encoding UTF8 | ConvertFrom-Json)
}

function Save-Transfer($Transfer) { Write-Record $script:recordPath $Transfer }

# For steps that the folders themselves show as done: a full disk, which an
# update can be the cause of, must not keep them from being undone.
function Save-TransferIfRoom($Transfer) {
    try { Save-Transfer $Transfer } catch { if ((Win32-Code $_) -notin @(39, 112)) { throw } }
}

function Rename-Record([string]$Path) {
    if ($script:recordPath -eq $Path) { return }
    Replace-File $script:recordPath $Path
    $script:recordPath = $Path
}

function Remove-Record {
    $script:changing = $script:recordPath
    $stream = Open-ReadLocked $script:recordPath
    try { $hash = Stream-Hash $stream } finally { $stream.Dispose() }
    Remove-MatchingFile (Split-Path $script:recordPath -Parent) (Split-Path $script:recordPath -Leaf) $hash
    if (Test-Path -LiteralPath $script:recordPath) { throw '安装回执在完成期间发生变化，已保留待核对。' }
}

# Halves of a record that a power cut left before they got its name.
function Remove-RecordHalves {
    $name = (Split-Path $Target -Leaf) + '.cage-installation.json'
    foreach ($file in Get-ChildItem -LiteralPath (Split-Path $Target -Parent) -File -Force -Filter ($name + '.*.tmp')) {
        if ($file.Name.Substring($name.Length) -match '^(\.prepared)?\.[0-9a-f]{32}\.tmp$') { try { [IO.File]::Delete($file.FullName) } catch { } }
    }
}

# The folders below Cage-preserved-files/<id> that only led to an entry which
# has gone back.
function Remove-RecoveryFolders([string]$Root, [string]$Destination) {
    $parts = $Destination -split '/'
    if ($parts[0] -ne 'Cage-preserved-files' -or $parts[1] -notmatch '^[0-9a-f]{32}$') { return }
    for ($depth = $parts.Count - 1; $depth -ge 2; $depth--) {
        $folder = Join-Path $Root ($parts[0..($depth - 1)] -join '/')
        if (![IO.Directory]::Exists($folder)) { continue }
        if (@(Get-ChildItem -LiteralPath $folder -Force).Count) { return }
        [IO.Directory]::Delete($folder)
    }
}

# Moves the personal entries of a record between the previous application and
# the stage and keeps each state. A run that was stopped after a move and
# before its record is noticed by where the entry is.
function Move-Personal($Transfer, [string]$Way, [string]$FromRoot, [string]$ToRoot, [switch]$Settling) {
    $moves = @($Transfer.moves)
    if ($Way -eq 'restore') { [Array]::Reverse($moves) }
    foreach ($entry in $moves) {
        if ($Way -eq 'restore' -and $entry.state -notin @('moving','moved')) { Remove-RecoveryFolders $FromRoot $entry.destination; continue }
        $from = Join-Path $FromRoot $(if ($Way -eq 'move') { $entry.path } else { $entry.destination })
        $to = Join-Path $ToRoot $(if ($Way -eq 'move') { $entry.destination } else { $entry.path })
        if (!(Get-Item -LiteralPath $from -Force -ErrorAction SilentlyContinue)) {
            $arrived = [bool](Get-Item -LiteralPath $to -Force -ErrorAction SilentlyContinue)
            if ($Way -eq 'restore') {
                if (!$arrived -and !$Settling) { throw ('待恢复的个人文件无法定位，回执已保留：' + $entry.path) }
                Remove-RecoveryFolders $FromRoot $entry.destination
                $entry.state = if ($arrived) { 'restored' } else { 'absent' }
                Save-TransferIfRoom $Transfer
            } elseif ($entry.state -eq 'prepared') { $entry.state = 'absent'; Save-Transfer $Transfer }
            elseif ($entry.state -eq 'moving' -and $arrived) { $entry.state = 'moved'; Save-Transfer $Transfer }
            continue
        }
        [IO.Directory]::CreateDirectory((Split-Path $to -Parent)) | Out-Null
        if ($Way -eq 'move') { $entry.state = 'moving'; Save-Transfer $Transfer }
        $script:changing = $from
        $moved = $false
        try {
            if ($entry.directory) { [IO.Directory]::Move($from, $to) } else { [IO.File]::Move($from, $to) }
            $moved = $true
            if ($Way -eq 'restore') { Remove-RecoveryFolders $FromRoot $entry.destination }
            if ($Way -eq 'move') { $entry.state = 'moved'; Save-Transfer $Transfer }
            else { $entry.state = 'restored'; Save-TransferIfRoom $Transfer }
        } catch {
            if ($Way -eq 'move' -and !$moved) { $entry.state = 'failed'; Save-Transfer $Transfer }
            throw
        }
    }
}

function Test-HasExistingContent([string]$Path) {
    if (!$Path) { return $false }
    $item = $null
    try { $item = Get-Item -LiteralPath $Path -Force -ErrorAction Stop }
    catch [Management.Automation.ItemNotFoundException], [IO.FileNotFoundException], [IO.DirectoryNotFoundException] {
        return $false
    } catch {
        return $true
    }
    # Windows PowerShell 5.1 finds nothing and reports no error for a path
    # that does not exist and has a square bracket in it.
    if (!$item) { return $false }
    if (!$item.PSIsContainer -or ($item.Attributes -band [IO.FileAttributes]::ReparsePoint)) { return $true }
    try { return @(Get-ChildItem -LiteralPath $Path -Force -ErrorAction Stop).Count -gt 0 }
    catch { return $true }
}

# A running process maps the replaced version's program images, so cleanup can
# neither delete them nor move their folder. Bytes that still match the receipt
# hold no user data and need no recovery; only then may that folder remain.
# Another process may hold a verified and deleted file open with delete
# sharing: it stays listed and blocks the move, but opening it is denied while
# its deletion is pending. Any other file that cannot be read keeps the receipt.
function Test-OnlyProgramFiles([string]$Root, $Files, $PendingDeletions) {
    $owned = @{}
    foreach ($entry in $Files) { $owned[$entry.path] = $entry.sha256 }
    $found = $false
    foreach ($item in Read-Tree $Root $null) {
        if ($item.Attributes -band [IO.FileAttributes]::ReparsePoint) { return $false }
        if ($item.PSIsContainer) { continue }
        $relative = Relative-Path $Root $item.FullName
        if (!$owned.ContainsKey($relative)) { return $false }
        try { $stream = Open-ReadLocked $item.FullName }
        catch [UnauthorizedAccessException] {
            if (!$PendingDeletions.Contains([IO.Path]::GetFullPath($item.FullName))) { return $false }
            $found = $true
            continue
        } catch { return $false }
        try { if ((Stream-Hash $stream) -ne $owned[$relative]) { return $false } } finally { $stream.Dispose() }
        $found = $true
    }
    return $found
}

function Complete-Transfer([string]$RetainedBackup, [switch]$Settling) {
    $transfer = Read-Transfer
    if ($transfer.kind -ne 'cage-installation' -or !(Test-Path -LiteralPath (Join-Path $Target $identityName))) { throw '安装目录尚未恢复，事务回执已保留。' }
    $retained = $RetainedBackup -and $transfer.backupPath -and
        [IO.Path]::GetFullPath($transfer.backupPath).TrimEnd([IO.Path]::DirectorySeparatorChar) -eq [IO.Path]::GetFullPath($RetainedBackup).TrimEnd([IO.Path]::DirectorySeparatorChar)
    if ($transfer.backupPath -and !$retained -and (Test-Path -LiteralPath $transfer.backupPath)) { throw ('旧目录仍需恢复，事务回执已保留：' + $transfer.backupPath) }
    foreach ($entry in $transfer.moves) {
        # Long after an interruption its user may have deleted such an entry;
        # settling has looked through both other folders already.
        if ($Settling -or $entry.state -eq 'absent') { continue }
        $relative = if ($entry.state -eq 'moved') { $entry.destination } else { $entry.path }
        if (!(Get-Item -LiteralPath (Join-Path $Target $relative) -Force -ErrorAction SilentlyContinue)) { throw ('个人文件尚未恢复，事务回执已保留：' + $relative) }
    }
    Remove-Record
}

# Deletes the verified files of the previous application and moves whatever
# else is in its folder into the new one.
function Clear-Previous($Transfer, [string]$Previous, [switch]$Settling) {
    # From here on the previous application cannot come back whole.
    $Transfer | Add-Member -NotePropertyName phase -NotePropertyValue 'cleaning' -Force
    Save-TransferIfRoom $Transfer
    $deleted = [Collections.Generic.HashSet[string]]::new([StringComparer]::OrdinalIgnoreCase)
    # A reused folder can hold no old program file; @($null) would name one.
    $ownedPaths = [string[]]@(foreach ($entry in @($Transfer.files)) { if ($entry.path) { $entry.path } })
    $actual = @(Read-Tree $Previous $ownedPaths | Where-Object { !($_.Attributes -band [IO.FileAttributes]::ReparsePoint) } | ForEach-Object { Relative-Path $Previous $_.FullName })
    foreach ($entry in $Transfer.files) {
        if ($entry.path -notin $actual) { continue }
        try {
            if ($entry.destination) {
                $copy = Open-ReadLocked (Join-Path $Target $entry.destination)
                try { if ((Stream-Hash $copy) -ne $entry.sha256) { continue } } finally { $copy.Dispose() }
            }
            Remove-MatchingFile $Previous $entry.path $entry.sha256 $deleted
        } catch { Write-Output '安装期间变化或被占用的文件已保留在旧目录。' }
    }
    Remove-EmptyDirectories $Previous $Transfer.directories
    $retainedBackup = $null
    if (@(Get-ChildItem -LiteralPath $Previous -Force).Count) {
        $recovery = Join-Path $Target ('Cage-preserved-files/late-' + [guid]::NewGuid().ToString('N'))
        $preserved = Split-Path $recovery -Parent
        $createdPreserved = !(Test-Path -LiteralPath $preserved)
        [IO.Directory]::CreateDirectory($preserved) | Out-Null
        $script:changing = $Previous
        try {
            [IO.Directory]::Move($Previous, $recovery)
            Write-Output ('安装期间变化的文件已保留在 ' + $recovery)
        } catch {
            $failure = $_
            if ($createdPreserved) { [IO.Directory]::Delete($preserved) }
            if (!(Test-OnlyProgramFiles $Previous $Transfer.files $deleted)) { throw $failure }
            $retainedBackup = $Previous
            Write-Output ('被替换的程序文件仍被占用，已留在 ' + $Previous + '，退出相关程序后可删除。')
        }
    } elseif (!(Remove-EmptyFolder $Previous)) { $retainedBackup = $Previous }
    Complete-Transfer $retainedBackup -Settling:$Settling
}

# A program that works in an emptied folder, or has it open, keeps the folder.
# That is no failure: every entry has already left it.
function Remove-EmptyFolder([string]$Path) {
    if (![IO.Directory]::Exists($Path)) { return $true }
    try { [IO.Directory]::Delete($Path); return $true }
    catch { Write-Host ('空文件夹仍被占用，已留下，可自行删除：' + $Path); return $false }
}

function File-Hash([string]$Path) {
    if (!(Test-Path -LiteralPath $Path -PathType Leaf)) { return $null }
    $stream = Open-ReadLocked $Path
    try { return (Stream-Hash $stream) } finally { $stream.Dispose() }
}

# A second name for Cage.exe, or on FAT and exFAT a copy that gets its name
# once it is complete.
function Copy-Launcher([string]$From, [string]$To) {
    if (Get-Item -LiteralPath $To -Force -ErrorAction SilentlyContinue) { return }
    $script:changing = $To
    if ($env:OS -eq 'Windows_NT') {
        Initialize-VerifiedDeletion
        try { [CageVerifiedFile]::Link($To, $From); return } catch { }
    }
    $temporary = $To + '.copying'
    if (Test-Path -LiteralPath $temporary) { [IO.File]::Delete($temporary) }
    [IO.File]::Copy($From, $temporary)
    Flush-Files (Split-Path $temporary -Parent) @(Split-Path $temporary -Leaf)
    [IO.File]::Move($temporary, $To)
}

# Puts the staged Cage.exe over the installed one, which stays in the backup.
function Enter-Launcher([string]$Application, [string]$Stage, [string]$Backup) {
    $staged = Join-Path $Stage $launcherName
    if (!(Test-Path -LiteralPath $staged -PathType Leaf)) { return }
    $installed = Join-Path $Application $launcherName
    $present = Get-Item -LiteralPath $installed -Force -ErrorAction SilentlyContinue
    if ($present) {
        # Windows refuses to rename over a read-only file.
        if ($present.IsReadOnly) { $present.IsReadOnly = $false }
        Copy-Launcher $installed (Join-Path $Backup $launcherName)
    }
    Replace-File $staged $installed
}

function Entry-Names([string]$Root) {
    $names = [Collections.Generic.HashSet[string]]::new([StringComparer]::OrdinalIgnoreCase)
    if ($Root -and [IO.Directory]::Exists($Root)) { foreach ($entry in Get-ChildItem -LiteralPath $Root -Force) { $null = $names.Add($entry.Name) } }
    return ,$names
}

# The top-level entries of the installation folder that came out of the
# stage, told by which of the three folders has each name: an entry moves in
# one step, so the stage has lost what arrived, and the previous application
# is in the backup by then. Cage.exe is looked after by itself.
function Arrived-Entries([string]$Application, $Transfer) {
    $stageNames = Entry-Names $Transfer.stagePath
    $backupNames = Entry-Names $Transfer.backupPath
    # A personal entry in the stage has left its name to the new application.
    $previous = [Collections.Generic.HashSet[string]]::new([StringComparer]::OrdinalIgnoreCase)
    $waiting = @($Transfer.moves | Where-Object { $_.state -notin @('moving','moved') })
    foreach ($path in @(@($Transfer.files) + $waiting | ForEach-Object { $_.path }) + @($Transfer.directories)) {
        if ($path) { $null = $previous.Add(($path -split '/')[0]) }
    }
    $new = [Collections.Generic.HashSet[string]]::new([StringComparer]::OrdinalIgnoreCase)
    foreach ($name in @($Transfer.stageEntries)) { if ($name) { $null = $new.Add($name) } }
    if (!$new.Count) {
        # Written by an installer or updater up to 0.3.4.
        $list = if ($stageNames.Contains($manifestName)) { $Transfer.stagePath } else { $Application }
        $listed = Read-FileManifest (Join-Path $list $manifestName)
        # The restore copy of an application without a file list names only
        # its marker: then the backup alone tells.
        if ($listed.Count -and !$listed.ContainsKey($launcherName)) { $new.UnionWith($backupNames) }
        foreach ($path in $listed.Keys) { $null = $new.Add(($path -split '/')[0]) }
        foreach ($name in @($manifestName, 'Uninstall.exe')) { $null = $new.Add($name) }
    }
    $personal = [Collections.Generic.HashSet[string]]::new([StringComparer]::OrdinalIgnoreCase)
    foreach ($entry in @($Transfer.moves)) {
        if ($entry.state -in @('moving','moved')) { $null = $personal.Add(($entry.destination -split '/')[0]) }
    }
    foreach ($name in (Entry-Names $Application)) {
        if ($name -eq $launcherName -or $name -in (Kept-Names $Transfer) -or $stageNames.Contains($name)) { continue }
        if ($personal.Contains($name)) { $name; continue }
        if ($new.Contains($name) -and ($backupNames.Contains($name) -or !$previous.Contains($name))) { $name }
    }
}

# CageData never moves, whatever the record says.
function Kept-Names($Transfer) { return @(@($Transfer.keepInPlace) + 'CageData' | Where-Object { $_ }) }

# Puts the previous application back, from any point of the transaction: the
# new entries return to the stage, the personal ones to the backup, the backup
# to the installation folder, and Cage.exe last. Every step is a rename that a
# later run finds done or not done.
function Restore-Previous([string]$Application, $Transfer, [string]$Stage, [string]$Backup, [switch]$KeepStage) {
    # Without its backup folder an update has everything back already.
    if (!$Transfer.backupPath -or [IO.Directory]::Exists($Backup)) {
        foreach ($name in @(Arrived-Entries $Application $Transfer)) {
            [IO.Directory]::CreateDirectory($Stage) | Out-Null
            Move-Entry (Join-Path $Application $name) (Join-Path $Stage $name)
        }
    }
    $installed = Join-Path $Application $launcherName
    $previousLauncher = $null
    if ($Backup -and [IO.Directory]::Exists($Backup)) {
        [IO.Directory]::CreateDirectory($Application) | Out-Null
        Move-Personal $Transfer 'restore' $Stage $Backup -Settling
        $partial = Join-Path $Backup ($launcherName + '.copying')
        if (Test-Path -LiteralPath $partial) { [IO.File]::Delete($partial) }
        $aside = $null
        foreach ($name in (Entry-Names $Backup)) {
            if ($name -eq $launcherName) { $previousLauncher = Join-Path $Backup $name; continue }
            $original = Join-Path $Application $name
            if (Get-Item -LiteralPath $original -Force -ErrorAction SilentlyContinue) {
                # Another program created it since. Remove-Stage keeps it.
                if (!$aside) { $aside = Join-Path $Stage ('late-' + [guid]::NewGuid().ToString('N')); [IO.Directory]::CreateDirectory($aside) | Out-Null }
                Move-Entry $original (Join-Path $aside $name)
            }
            Move-Entry (Join-Path $Backup $name) $original
        }
    }
    if ($previousLauncher) {
        $previousHash = File-Hash $previousLauncher
        $presentHash = File-Hash $installed
        $foreign = $presentHash -and $script:recordPath -ne $Receipt -and $Transfer.launcher -and $Transfer.launcher.next -ne $presentHash
        # Under its second name the record can outlast another installation,
        # by a version that does not know that name: its Cage.exe stays.
        if ($presentHash -eq $previousHash -or $foreign) { $script:changing = $previousLauncher; [IO.File]::Delete($previousLauncher) }
        else {
            if ($script:recordPath -eq $Receipt) {
                $Transfer | Add-Member -NotePropertyName launcher -NotePropertyValue @{previous = $previousHash; next = $presentHash} -Force
                Save-TransferIfRoom $Transfer
                Rename-Record ($Receipt + $earlySuffix)
            }
            if ($KeepStage -and $presentHash -and [IO.Directory]::Exists($Stage)) { Copy-Launcher $installed (Join-Path $Stage $launcherName) }
            Replace-File $previousLauncher $installed
        }
    } elseif ($Transfer.launcher -and !$Transfer.launcher.previous -and (Test-Path -LiteralPath $installed -PathType Leaf) -and
        !(Test-Path -LiteralPath (Join-Path $Stage $launcherName)) -and (File-Hash $installed) -eq $Transfer.launcher.next) {
        # The folder had no Cage.exe before.
        [IO.Directory]::CreateDirectory($Stage) | Out-Null
        Move-Entry $installed (Join-Path $Stage $launcherName)
    }
    if ($Backup) { $null = Remove-EmptyFolder $Backup }
}

# Deletes a stage that is no longer needed: its verified files, then the file
# list, so that a run that was stopped in between can still verify the rest.
# Anything else in it goes into the installation folder.
function Remove-Stage([string]$Application, $Transfer) {
    $stage = $Transfer.stagePath
    if (!(Test-HasExistingContent $stage)) { $null = Remove-EmptyFolder $stage; return }
    $listed = Read-FileManifest (Join-Path $stage $manifestName)
    foreach ($path in @($listed.Keys)) { try { Remove-MatchingFile $stage $path $listed[$path] } catch { } }
    $directories = [string[]]@(Directory-Paths (@($listed.Keys) + @($Transfer.moves | ForEach-Object { $_.destination } | Where-Object { $_ })) | ForEach-Object { $_ } | Where-Object { $_ })
    if ($directories) { Remove-EmptyDirectories $stage $directories }
    $foreign = @(Read-Tree $stage $null | Where-Object {
        $relative = Relative-Path $stage $_.FullName
        $relative -ne $manifestName -and !$listed.ContainsKey($relative) -and $relative -notin $directories
    })
    $list = Join-Path $stage $manifestName
    if (!$foreign.Count -and @(Get-ChildItem -LiteralPath $stage -Force).Count -eq [int](Test-Path -LiteralPath $list)) {
        if (Test-Path -LiteralPath $list) { Remove-MatchingFile $stage $manifestName (File-Hash $list) }
        $null = Remove-EmptyFolder $stage
        return
    }
    if ($foreign.Count -and (Test-Path -LiteralPath (Join-Path $Application $identityName) -PathType Leaf)) {
        $late = Join-Path $Application ('Cage-preserved-files/late-' + [guid]::NewGuid().ToString('N'))
        [IO.Directory]::CreateDirectory((Split-Path $late -Parent)) | Out-Null
        try { [IO.Directory]::Move($stage, $late); Write-Host ('安装期间变化的文件已保留在 ' + $late); return } catch { }
    }
    Write-Host ('暂存文件夹里还有文件，已留下：' + $stage)
}

# Why a transaction cannot settle, for Write-Report: one word that the
# installer and the App put into a sentence of their own language.
function Stop-Settling([string]$Cause, [string]$Path, [string]$Message) {
    $script:settlingCause = $Cause
    $script:changing = $Path
    throw $Message
}

function Settling-Cause($Failure) {
    if ($settlingCause) { return $settlingCause }
    $code = Win32-Code $Failure
    # Windows also answers 5 for a folder with an open file below it.
    if ($code -in @(5, 32, 33)) { return 'in_use' }
    if ($code -in @(39, 112)) { return 'disk_full' }
    return 'failed'
}

function Write-Report([string]$Outcome, [string]$Path, [int]$Code) {
    if (!$ReportFile) { return }
    try { [IO.File]::WriteAllText($ReportFile, ($Outcome + "`r`n" + $Path + "`r`n" + $Code + "`r`n"), [Text.UnicodeEncoding]::new($false, $false)) } catch { }
}

# The first listed file that is missing or broken, or nothing. The user may
# have changed any that is neither a program nor empty.
function First-Damaged([string]$Root, $Listed) {
    foreach ($path in $Listed.Keys) {
        $file = Join-Path $Root $path
        if ((File-Hash $file) -eq $Listed[$path]) { continue }
        if (!(Test-Path -LiteralPath $file -PathType Leaf) -or $path -match '\.(exe|dll|sys)$' -or !([IO.FileInfo]$file).Length) { return $path }
    }
}

# Whether the installation folder has every entry of the new application.
function Test-Published($Transfer) {
    $listed = Read-FileManifest (Join-Path $Target $manifestName)
    if (!$listed.Count) { return $false }
    # Only Cage.exe was exchanged when somebody removed the stage.
    if ($Transfer.launcher -and $Transfer.launcher.previous -ne $Transfer.launcher.next -and $listed[$launcherName] -eq $Transfer.launcher.previous) { return $false }
    $present = Entry-Names $Target
    foreach ($path in $listed.Keys) { if (!$present.Contains(($path -split '/')[0])) { return $false } }
    return $true
}

function Test-PreviousWhole($Transfer) {
    if (!@($Transfer.files).Count) { return $false }
    foreach ($entry in $Transfer.files) { if ((File-Hash (Join-Path $Transfer.backupPath $entry.path)) -ne $entry.sha256) { return $false } }
    return $true
}

# The updater's rollback installs a copy of the previous version from
# <installation>.restore-<id>. The version it replaces did not start, so the
# rollback is carried on rather than undone while that copy is whole.
function Test-Rollback([string]$Stage) {
    $prefix = $Target + '.restore-'
    $id = [guid]::Empty
    return $Stage -and $Stage.StartsWith($prefix, [StringComparison]::OrdinalIgnoreCase) -and [guid]::TryParse($Stage.Substring($prefix.Length), [ref]$id)
}

function Test-RestoreWhole($Transfer) {
    $stage = $Transfer.stagePath
    $list = if (Test-Path -LiteralPath (Join-Path $stage $manifestName)) { $stage } else { $Target }
    $listed = Read-FileManifest (Join-Path $list $manifestName)
    if (!$listed.Count) { return $false }
    $staged = Entry-Names $stage
    foreach ($path in $listed.Keys) {
        $root = if ($staged.Contains(($path -split '/')[0])) { $stage } else { $Target }
        if ((File-Hash (Join-Path $root $path)) -ne $listed[$path]) { return $false }
    }
    return $true
}

function Resume-Rollback($Transfer) {
    $stage = $Transfer.stagePath
    $backup = $Transfer.backupPath
    [IO.Directory]::CreateDirectory($backup) | Out-Null
    $arrived = @(Arrived-Entries $Target $Transfer)
    Enter-Launcher $Target $stage $backup
    Rename-Record $Receipt
    foreach ($name in (Entry-Names $Target)) {
        if ($name -eq $launcherName -or $name -in $arrived -or $name -in (Kept-Names $Transfer)) { continue }
        $destination = Join-Path $backup $name
        # Created since by another program: Clear-Previous keeps it.
        if (Get-Item -LiteralPath $destination -Force -ErrorAction SilentlyContinue) { $destination += '.late-' + [guid]::NewGuid().ToString('N') }
        Move-Entry (Join-Path $Target $name) $destination
    }
    Move-Personal $Transfer 'move' $backup $stage
    foreach ($name in (Entry-Names $stage)) { Move-Entry (Join-Path $stage $name) (Join-Path $Target $name) }
    $null = Remove-EmptyFolder $stage
    Clear-Previous $Transfer $backup -Settling
}

# Completes or undoes what an interrupted transaction left, by its record and
# by what the three folders hold. The new application is completed when all of
# it is in the installation folder; otherwise the previous one comes back.
# Running it again after another interruption carries on. Returns which
# version the folder has now: previous, installed, or damaged when files of
# it are missing and only a new installation can bring them.
function Settle-Record([string]$Path) {
    $script:recordPath = $Path
    $script:changing = $Path
    $text = [IO.File]::ReadAllText($Path, [Text.Encoding]::UTF8)
    $transfer = $null
    try { $transfer = $text.TrimStart([char]0xFEFF) | ConvertFrom-Json } catch { }
    if (!$transfer) {
        # Up to 0.3.4 a power cut could empty the record. A whole program
        # still opens; its record is set aside with the folders it named.
        $listed = Read-FileManifest (Join-Path $Target $manifestName)
        if (!$listed.Count -or (First-Damaged $Target $listed)) { Stop-Settling 'unreadable' $Path '安装回执无法读取，已保留。' }
        Rename-Record ($Path + '.' + [guid]::NewGuid().ToString('N') + '.bak')
        return 'installed'
    }
    $parent = Split-Path $Target -Parent
    $full = { param($value) if ($value) { [IO.Path]::GetFullPath([string]$value).TrimEnd([IO.Path]::DirectorySeparatorChar) } }
    if ($transfer.kind -cne 'cage-installation' -or $transfer.version -ne 1 -or !$transfer.stagePath -or
        ($transfer.installPath -and (& $full $transfer.installPath) -ne $Target)) {
        Stop-Settling 'unclear' $Path '安装回执不属于这个安装目录，已保留。'
    }
    foreach ($name in @('stagePath', 'backupPath')) {
        if (!$transfer.$name) { continue }
        $transfer.$name = & $full $transfer.$name
        $item = Get-Item -LiteralPath $transfer.$name -Force -ErrorAction SilentlyContinue
        if ((Split-Path $transfer.$name -Parent) -ne $parent -or $transfer.$name -eq $Target -or
            ($item -and (!$item.PSIsContainer -or $item.Attributes -band [IO.FileAttributes]::ReparsePoint))) {
            Stop-Settling 'unclear' $transfer.$name '安装回执记录的文件夹无效，已保留。'
        }
    }
    $early = $Path -ne $Receipt
    $rollback = Test-Rollback $transfer.stagePath
    $staged = Test-HasExistingContent $transfer.stagePath
    $previous = if ($transfer.backupPath) { Test-HasExistingContent $transfer.backupPath } else { $false }
    $damaged = $null
    $complete = $transfer.phase -eq 'cleaning'
    if (!$complete -and !$early -and !$staged -and $previous -and $Direction -ne 'back' -and (Test-Published $transfer)) {
        $complete = $true
        $damaged = First-Damaged $Target (Read-FileManifest (Join-Path $Target $manifestName))
        if ($damaged -and (Test-PreviousWhole $transfer)) { $complete = $false; $damaged = $null }
    }
    if ($complete -or (!$staged -and !$previous)) {
        # Everything has arrived, or went back and only the record is left.
        $old = @($transfer.files | Where-Object { $_.path -eq $manifestName } | ForEach-Object { $_.sha256 })
        $list = File-Hash (Join-Path $Target $manifestName)
        $returned = !$complete -and ($early -or $(if ($old.Count) { $list -eq $old[0] } else { !$list }))
        if ($early -and $transfer.launcher -and $transfer.launcher.previous -and $transfer.launcher.previous -ne $transfer.launcher.next -and
            (File-Hash (Join-Path $Target $launcherName)) -eq $transfer.launcher.next) { $damaged = $launcherName }
        $null = Remove-EmptyFolder $transfer.stagePath
        if ($previous) { Clear-Previous $transfer $transfer.backupPath -Settling | Out-Null }
        else {
            if ($transfer.backupPath) { $null = Remove-EmptyFolder $transfer.backupPath }
            Remove-Record
        }
        if ($damaged) { $script:changing = Join-Path $Target $damaged; return 'damaged' }
        if ($returned -ne $rollback) { return 'previous' }
        return 'installed'
    }
    if ($rollback -and $staged -and $Direction -ne 'back' -and (Test-RestoreWhole $transfer)) {
        try { Resume-Rollback $transfer | Out-Null; return 'previous' }
        catch {
            # What the user can clear away is worth another try; anything else
            # leaves the version that was installed.
            if ((Settling-Cause $_) -ne 'failed') { throw }
        }
    }
    Restore-Previous $Target $transfer $transfer.stagePath $transfer.backupPath -KeepStage:$rollback
    if ($transfer.backupPath -and (Test-HasExistingContent $transfer.backupPath)) { Stop-Settling 'unclear' $transfer.backupPath '旧目录中仍有文件，已保留。' }
    if (!$rollback) { Remove-Stage $Target $transfer }
    Remove-Record
    if ($rollback) { return 'installed' }
    return 'previous'
}

# Both recovery entry points verify the same record against the chosen installation.
function Confirm-RolledBackInstallation($record, [string]$parent) {
    if ($record.kind -cne 'cage-installation' -or $record.version -ne 1 -or $record.installPath -ne $Target -or
        $record.moves -isnot [array] -or $record.moves.Count -ne 0 -or
        $record.files -isnot [array] -or !$record.files.Count -or $record.directories -isnot [array]) {
        throw '此回执不属于可核验的原位升级，或仍有待迁移条目。请保留回执。'
    }
    foreach ($sibling in @($record.stagePath, $record.backupPath)) {
        if (!$sibling -or !([IO.Path]::IsPathRooted($sibling)) -or (Split-Path ([IO.Path]::GetFullPath($sibling)) -Parent) -ne $parent) {
            throw '回执中的暂存或备份目录无效。请保留回执。'
        }
        $present = $null
        try { $present = Get-Item -LiteralPath $sibling -Force -ErrorAction Stop }
        catch [Management.Automation.ItemNotFoundException] { continue }
        if ($present) { throw '暂存或备份目录仍存在，请先核对其中的文件。' }
    }
    $checked = @{}
    foreach ($entry in $record.files) {
        if (!$entry.path -or $entry.sha256 -notmatch '^[0-9a-f]{64}$' -or $checked.ContainsKey($entry.path)) {
            throw '回执中的文件记录不完整或重复。'
        }
        $stream = [CageVerifiedFile]::OpenRead($Target, $entry.path)
        try { $actual = Stream-Hash $stream } finally { $stream.Dispose() }
        if ($actual -ne $entry.sha256) { throw ('原安装文件的 SHA-256 不匹配：' + $entry.path) }
        $checked[$entry.path] = $actual
    }
    foreach ($required in @($identityName, $manifestName, 'Cage.exe', 'Uninstall.exe')) {
        if (!$checked.ContainsKey($required)) { throw ('回执缺少原程序文件：' + $required) }
    }
    $original = Read-FileManifest (Join-Path $Target $manifestName)
    if (!$original.Count -or (Get-Content -LiteralPath (Join-Path $Target $identityName) -Raw).Trim() -cne 'io.github.lee-xeo.claude-cage') { throw '无法核实原安装清单或应用标识。' }
    foreach ($name in $original.Keys) {
        if ($checked[$name] -ne $original[$name]) { throw ('原安装清单与回执不一致：' + $name) }
    }
    foreach ($relative in $record.directories) {
        if (!$relative -or $relative -match '(^/|[\\:]|(^|/)\.\.?(/|$))') { throw '回执中的目录无效。' }
        $directory = $Target
        foreach ($part in $relative.Split('/')) {
            $directory = Join-Path $directory $part
            $item = Get-Item -LiteralPath $directory -Force -ErrorAction Stop
            if (!$item.PSIsContainer -or ($item.Attributes -band [IO.FileAttributes]::ReparsePoint)) { throw '回执目录已被替换。' }
        }
    }
    return $checked.Count
}

$Target = [IO.Path]::GetFullPath($Target).TrimEnd([IO.Path]::DirectorySeparatorChar)
foreach ($rootPath in @($Target, $Source)) {
    if (!$rootPath) { continue }
    $rootEntry = Get-Item -LiteralPath $rootPath -Force -ErrorAction SilentlyContinue
    if ($rootEntry -and $rootEntry.Attributes -band [IO.FileAttributes]::ReparsePoint) {
        throw ('安装目录本身是文件系统链接，原文件已保留。请选择实际程序目录：' + $rootPath)
    }
}
if ($Operation -eq 'prepare') {
    $diagnosticStep = 'reading_new_manifest'
    foreach ($pending in @($Receipt, ($Receipt + $earlySuffix))) {
        if (Test-Path -LiteralPath $pending) { throw ('仍有未完成的安装事务，请保留并检查回执：' + $pending) }
    }
    # Completing the receipt deletes it through the verified-deletion type.
    # Compiling it before the receipt exists stops an installation that could
    # not complete before any file is published.
    if ($env:OS -eq 'Windows_NT') {
        $diagnosticStep = 'loading_verified_deletion'
        Initialize-VerifiedDeletion
        $diagnosticStep = 'reading_new_manifest'
    }
    $current = Read-FileManifest (Join-Path $Target $manifestName)
    $legacySnapshot = !$current.Count -and $LegacyTarget
    if ($legacySnapshot) {
        $identity = Open-ReadLocked (Join-Path $Target $identityName)
        try { $current[$identityName] = Stream-Hash $identity } finally { $identity.Dispose() }
    }
    if (!$current.Count) { throw '新程序缺少有效文件清单，安装已停止。' }
    $diagnosticStep = 'reading_new_uninstaller'
    $uninstaller = Open-ReadLocked (Join-Path $Target 'Uninstall.exe')
    try { $current['Uninstall.exe'] = Stream-Hash $uninstaller } finally { $uninstaller.Dispose() }
    $transfers = [Collections.Generic.List[object]]::new()
    $moves = [Collections.Generic.List[object]]::new()
    $directories = @()
    $recovery = 'Cage-preserved-files/' + [guid]::NewGuid().ToString('N')
    $programDirectories = Directory-Paths @($current.Keys)
    if ($Source -and (Test-Path -LiteralPath $Source -PathType Container)) {
        $diagnosticStep = 'scanning_previous_installation'
        $Source = [IO.Path]::GetFullPath($Source).TrimEnd([IO.Path]::DirectorySeparatorChar)
        $previous = Read-FileManifest (Join-Path $Source $manifestName)
        $previousDirectories = Directory-Paths @($previous.Keys)
        $pending = [Collections.Generic.Queue[string]]::new()
        $pending.Enqueue($Source)
        while ($pending.Count) {
          foreach ($entry in Get-ChildItem -LiteralPath $pending.Dequeue() -Force) {
            $relative = Relative-Path $Source $entry.FullName
            if ($relative -in $KeepInPlace) { continue }
            $isLink = [bool]($entry.Attributes -band [IO.FileAttributes]::ReparsePoint)
            $programContent = $previous.ContainsKey($relative) -or (
                $programDirectories.Contains((Split-Path $relative -Parent).Replace('\', '/')) -and
                ($entry.Extension -in @('.dll','.exe','.ocx','.sys','.pyd','.so','.dylib') -or $entry.Name -eq 'node_modules'))
            $hasOwnedChildren = $previousDirectories.Contains($relative)
            # A legacy rollback snapshot also contains old personal files.
            # The failed candidate's manifest identifies its program paths, so
            # current personal content can return to its original location.
            if ($legacySnapshot -and $previous.Count -and !$programContent -and !$hasOwnedChildren -and
                $relative -notin @($manifestName, 'Cage-preserved-files')) {
                $oldCopy = Get-Item -LiteralPath (Join-Path $Target $relative) -Force -ErrorAction SilentlyContinue
                if ($oldCopy) {
                    $oldDestination = Join-Path $Target ($recovery + '/previous/' + $relative)
                    [IO.Directory]::CreateDirectory((Split-Path $oldDestination -Parent)) | Out-Null
                    if ($oldCopy.Attributes -band [IO.FileAttributes]::Directory) { [IO.Directory]::Move($oldCopy.FullName, $oldDestination) }
                    else { [IO.File]::Move($oldCopy.FullName, $oldDestination) }
                }
            }
            if ($isLink -or ($entry.PSIsContainer -and !$hasOwnedChildren -and !(Test-Path -LiteralPath (Join-Path $Target $relative) -PathType Container))) {
                $moves.Add(@{path = $relative; destination = (Preserved-Destination $relative $programContent); directory = ($entry.PSIsContainer -or [bool]($entry.Attributes -band [IO.FileAttributes]::Directory)); state = 'prepared'})
                continue
            }
            if ($entry.PSIsContainer) {
                $directories += $relative
                $pending.Enqueue($entry.FullName)
                continue
            }
            if (!$previous.ContainsKey($relative) -and !(Test-Path -LiteralPath (Join-Path $Target $relative)) -and $relative -ne $manifestName) {
                $moves.Add(@{path = $relative; destination = (Preserved-Destination $relative $programContent); directory = $false; state = 'prepared'})
                continue
            }
            $sourceStream = Open-ReadLocked $entry.FullName
            try {
                $hash = Stream-Hash $sourceStream
                if (($previous.ContainsKey($relative) -and $previous[$relative] -eq $hash) -or ($relative -eq $manifestName -and $previous.Count)) {
                    $transfers.Add(@{ path = $relative; sha256 = $hash; destination = $null })
                    continue
                }
                $path = Join-Path $Target $relative
                if (Test-Path -LiteralPath $path -PathType Leaf) {
                    $candidate = Open-ReadLocked $path
                    try { $same = (Stream-Hash $candidate) -eq $hash } finally { $candidate.Dispose() }
                    if ($same) {
                        $transfers.Add(@{ path = $relative; sha256 = $hash; destination = $relative })
                        continue
                    }
                }
                $moves.Add(@{path = $relative; destination = (Preserved-Destination $relative $programContent); directory = $false; state = 'prepared'})
            } finally { $sourceStream.Dispose() }
          }
        }
    }
    $diagnosticStep = 'writing_new_manifest'
    $files = @($current.Keys | Sort-Object | ForEach-Object { @{ path = $_; sha256 = $current[$_] } })
    @{ version = 1; files = $files } | ConvertTo-Json -Depth 4 | Set-Content -LiteralPath (Join-Path $Target $manifestName) -Encoding UTF8
    Flush-Files $Target (@($current.Keys) + $manifestName)
    $diagnosticStep = 'writing_transaction_receipt'
    $launcher = @{previous = $null; next = $null}
    if ($Source) { $launcher.previous = File-Hash (Join-Path $Source $launcherName) }
    $launcher.next = if ($current.ContainsKey($launcherName)) { $current[$launcherName] } else { File-Hash (Join-Path $Target $launcherName) }
    $entries = @(Entry-Names $Target | ForEach-Object { $_ })
    $record = @{kind = 'cage-installation'; version = 1; installPath = $Source; stagePath = $Target; backupPath = $Backup; files = @($transfers); directories = $directories; moves = @($moves); keepInPlace = @($KeepInPlace)
        stageEntries = $entries; launcher = $launcher}
    Write-Record $(if ($Deferred) { $Receipt + $earlySuffix } else { $Receipt }) $record
} elseif ($Operation -in @('move','restore')) {
    $diagnosticStep = 'moving_preserved_files'
    $transfer = Read-Transfer
    Move-Personal $transfer $Operation $Source $Target
    if ($Operation -eq 'move' -and @($transfer.moves | Where-Object { $_.destination.StartsWith('Cage-preserved-files/') }).Count) {
        Write-Output ('同名修改或旧程序文件已保留在 ' + (Join-Path $Target 'Cage-preserved-files'))
    }
} elseif ($Operation -eq 'cleanup') {
    $diagnosticStep = 'verifying_previous_file_ownership'
    Clear-Previous (Read-Transfer) $Source
} elseif ($Operation -eq 'detach') {
    # Source is the installation folder, Target the new backup folder.
    $diagnosticStep = 'detaching_previous_application'
    $transfer = Read-Transfer
    if ($transfer.kind -ne 'cage-installation' -or !$Source) { throw '安装事务回执无效，原安装目录已保留。' }
    if (Test-HasExistingContent $Target) { throw '备份目录已存在，原安装目录已保留。' }
    $Source = [IO.Path]::GetFullPath($Source).TrimEnd([IO.Path]::DirectorySeparatorChar)
    $stage = [string]$transfer.stagePath
    $keep = @($transfer.keepInPlace)
    try {
        [IO.Directory]::CreateDirectory($Target) | Out-Null
        if (Test-Path -LiteralPath (Join-Path $stage $launcherName) -PathType Leaf) {
            $keep += $launcherName
            Enter-Launcher $Source $stage $Target
        }
        Rename-Record $Receipt
        Move-TopLevel $Source $Target $keep -RemoveEmptyTarget
    } catch {
        $failure = $_
        # The staged folder stays complete: the updater tries again.
        try { Restore-Previous $Source $transfer $stage $Target -KeepStage } catch { }
        throw $failure
    }
} elseif ($Operation -eq 'attach') {
    # Source is a complete program folder: the staged update, or the previous
    # application during a rollback. Target is the installation folder.
    $diagnosticStep = 'attaching_application'
    if (!$Source) { throw '缺少待发布的程序目录。' }
    $Source = [IO.Path]::GetFullPath($Source).TrimEnd([IO.Path]::DirectorySeparatorChar)
    Move-TopLevel $Source $Target @()
    if (@(Get-ChildItem -LiteralPath $Source -Force).Count) { throw '程序目录仍有未发布的文件，已保留待核对。' }
    $null = Remove-EmptyFolder $Source
} elseif ($Operation -in @('verify-rollback', 'recover-rollback')) {
    $diagnosticStep = 'verifying_rolled_back_installation'
    $parent = Split-Path $Target -Parent
    $recordName = (Split-Path $Target -Leaf) + '.cage-installation.json'
    Initialize-VerifiedDeletion
    $recover = $Operation -eq 'recover-rollback'
    # Keep the original file handle through verification, archival and completion.
    $stream = if ($recover) { [CageVerifiedFile]::Open($parent, $recordName) }
        else { [CageVerifiedFile]::OpenRead($parent, $recordName) }
    try {
        $reader = [IO.StreamReader]::new($stream, [Text.Encoding]::UTF8, $true, 4096, $true)
        try { $record = $reader.ReadToEnd() | ConvertFrom-Json } finally { $reader.Dispose() }
        $count = Confirm-RolledBackInstallation $record $parent
        if ($recover) {
            # keepInPlace is an exclusion list, not an inventory. CageData may
            # live outside the installation. Recovery never traverses or moves it.
            $diagnosticStep = 'archiving_verified_receipt'
            $archive = Join-Path $parent ($recordName + '.' + [guid]::NewGuid().ToString('N') + '.bak')
            $output = [IO.File]::Open($archive, 'CreateNew', 'Write', 'None')
            try { $stream.Position = 0; $stream.CopyTo($output); $output.Flush($true) } finally { $output.Dispose() }
            [CageVerifiedFile]::Delete($stream)
        } else {
            Write-Output ("已核对原安装的 {0} 个文件。可将回执改名留档后重试升级。" -f $count)
        }
    } finally { $stream.Dispose() }
    if ($recover -and (Test-Path -LiteralPath (Join-Path $parent $recordName))) { throw '安装回执仍被占用，已保留恢复记录。' }
} elseif ($Operation -eq 'complete') {
    $diagnosticStep = 'completing_transaction_receipt'
    Complete-Transfer
} elseif ($Operation -eq 'heal') {
    # The in-app updater's rollback copies the previous App to
    # <installation>.restore-<id>, writes this receipt, then detaches. When
    # detaching fails it puts every entry back and the receipt stays, though
    # nothing moved (customer report, 0.2.2): the installation folder is as
    # before and every later installation stopped at the receipt. Only such
    # a receipt is archived; the restore copy stays where it is.
    $diagnosticStep = 'healing_unmoved_rollback'
    $transfer = Get-Content -LiteralPath $Receipt -Raw -Encoding UTF8 | ConvertFrom-Json
    $restorePrefix = $Target + '.restore-'
    $stage = [string]$transfer.stagePath
    $id = [guid]::Empty
    $unmoved = $transfer.kind -eq 'cage-installation' -and $transfer.version -eq 1 -and $transfer.installPath -and
        [IO.Path]::GetFullPath([string]$transfer.installPath).TrimEnd([IO.Path]::DirectorySeparatorChar) -eq $Target -and
        $stage.StartsWith($restorePrefix, [StringComparison]::OrdinalIgnoreCase) -and [guid]::TryParse($stage.Substring($restorePrefix.Length), [ref]$id) -and
        !($transfer.backupPath -and (Test-Path -LiteralPath ([string]$transfer.backupPath))) -and
        !@($transfer.moves | Where-Object { $_.state -ne 'prepared' }).Count -and
        (Test-Path -LiteralPath (Join-Path $Target $identityName) -PathType Leaf)
    if (!$unmoved) { throw '安装事务涉及已搬移的文件，回执已保留待核对。' }
    $archive = $Target + '.cage-installation-archived-' + [DateTime]::Now.ToString('yyyyMMdd-HHmmss') + '-' + $id.ToString('N').Substring(0, 8) + '.json'
    [IO.File]::Move($Receipt, $archive)
    Write-Output ('未搬移文件的更新回滚记录已归档：' + $archive)
} elseif ($Operation -eq 'settle') {
    $diagnosticStep = 'settling_interrupted_installation'
    $settlingCause = $null
    $outcome = 'none'
    try {
        foreach ($name in @($Receipt, ($Receipt + $earlySuffix))) {
            if (!(Test-Path -LiteralPath $name)) { continue }
            $settled = Settle-Record $name
            if ($outcome -eq 'none') { $outcome = $settled }
        }
    } catch {
        $failure = $_
        Write-Report (Settling-Cause $failure) $changing (Win32-Code $failure)
        throw $failure
    }
    Remove-RecordHalves
    Write-Report $outcome $(if ($outcome -eq 'damaged') { $changing }) 0
    Write-Output ('settled ' + $outcome)
} elseif ($Operation -eq 'discard-stage') {
    # Source is the installer's note of the folder it unpacked into, left by
    # an installation that stopped before it had a record. Only that folder
    # goes, and only while no record needs it.
    $diagnosticStep = 'discarding_unpacked_files'
    $stage = [IO.File]::ReadAllText($Source, [Text.Encoding]::Unicode).Trim([char]0xFEFF, [char]0, [char]13, [char]10, ' ')
    $parent = Split-Path $Target -Parent
    $item = $null
    if ($stage -match '\\nsa[0-9a-f]{1,4}\.tmp$' -and [IO.Path]::IsPathRooted($stage) -and [IO.Path]::GetFullPath($stage) -eq $stage -and (Split-Path $stage -Parent) -eq $parent) {
        $item = Get-Item -LiteralPath $stage -Force -ErrorAction SilentlyContinue
    }
    Remove-RecordHalves
    $needed = @(Get-ChildItem -LiteralPath $parent -File -Force -Filter '*.cage-installation.json*' | Where-Object {
        [IO.File]::ReadAllText($_.FullName, [Text.Encoding]::UTF8).Replace('\\', '\').IndexOf($stage, [StringComparison]::OrdinalIgnoreCase) -ge 0
    }).Count
    if ($item -and $item.PSIsContainer -and !($item.Attributes -band [IO.FileAttributes]::ReparsePoint) -and !$needed) { [IO.Directory]::Delete($stage, $true) }
    [IO.File]::Delete($Source)
} elseif ($Operation -eq 'close-app') {
    # An in-app update closed the App before it started the installer. A
    # window opened from the program folder since then runs the previous
    # version and takes the place of the version that the update starts,
    # which then cannot confirm and is rolled back (customer report, 0.2.2).
    # Only that window process closes, by its exact image; the controller
    # and the VM keep running. WMI gives the image: this 32-bit host cannot
    # read the modules of the 64-bit App.
    $diagnosticStep = 'closing_reopened_application'
    $launcher = Join-Path $Target 'Cage.exe'
    $closed = @()
    foreach ($process in @(Get-CimInstance -ClassName Win32_Process -Filter "Name = 'Cage.exe'")) {
        if (!$process.ExecutablePath -or ![string]::Equals([IO.Path]::GetFullPath($process.ExecutablePath), $launcher, [StringComparison]::OrdinalIgnoreCase)) { continue }
        Stop-Process -Id $process.ProcessId -Force -ErrorAction SilentlyContinue
        $closed += $process.ProcessId
    }
    foreach ($id in $closed) { Wait-Process -Id $id -Timeout 10 -ErrorAction SilentlyContinue }
    Write-Output ('closed ' + $closed.Count)
} elseif ($Operation -eq 'verify-stage') {
    # The update installer (Cage-<version>-windows-amd64-update.exe, built
    # with UPDATE_ONLY) installs a folder the App built from a patch instead of
    # a payload of its own. Before anything moves, that folder must hold
    # exactly the files of this installer's embedded list, with their
    # digests, and the same list; no link or other entry.
    $diagnosticStep = 'verifying_patched_files'
    $listed = Read-FileManifest $Manifest
    if ($listed.Count -eq 0) { throw 'The installer carries no valid file list.' }
    $root = [IO.Path]::GetFullPath($Target).TrimEnd([IO.Path]::DirectorySeparatorChar)
    $stagedList = Join-Path $root $manifestName
    if (!(Test-Path -LiteralPath $stagedList -PathType Leaf) -or
        (Get-FileHash -LiteralPath $stagedList -Algorithm SHA256).Hash -ne (Get-FileHash -LiteralPath $Manifest -Algorithm SHA256).Hash) {
        throw 'The staged file list is not this installer''s.'
    }
    $count = 0
    foreach ($entry in Get-ChildItem -LiteralPath $root -Recurse -Force) {
        if ($entry.Attributes -band [IO.FileAttributes]::ReparsePoint) { throw 'The staged folder holds a link.' }
        if ($entry.PSIsContainer) { continue }
        $relative = $entry.FullName.Substring($root.Length + 1).Replace('\', '/')
        if ($relative -eq $manifestName) { continue }
        if (!$listed.ContainsKey($relative)) { throw 'The staged folder holds a file the list does not name.' }
        if ((Get-FileHash -LiteralPath $entry.FullName -Algorithm SHA256).Hash.ToLowerInvariant() -ne $listed[$relative]) {
            throw 'A staged file differs from the list.'
        }
        $count++
    }
    if ($count -ne $listed.Count) { throw 'A listed file is missing from the staged folder.' }
    'verified'
} elseif ($Operation -eq 'inspect-stage') {
    # The installer could not unpack its payload into the staged folder
    # (#488). Facts for its diagnostics, compared with its embedded build
    # manifest: the first program file that is short (being written when
    # unpacking stopped) or else missing, how many files arrived complete and
    # the free space left on that drive. Older manifests have no sizes; then
    # only presence counts. NSIS reads stdout in the ANSI code page and puts
    # it into its diagnostics as is, so the JSON is ASCII only.
    $diagnosticStep = 'inspecting_unpacked_files'
    $value = Get-Content -LiteralPath $Manifest -Raw -Encoding UTF8 | ConvertFrom-Json
    $expected = @($value.files | ForEach-Object { @{path = [string]$_.path; size = $_.size} })
    if (!@($expected | Where-Object { $_.path -eq 'Uninstall.exe' }).Count) { $expected += @{path = 'Uninstall.exe'; size = $null} }
    $written = 0; $short = $null; $missing = $null
    foreach ($entry in $expected) {
        $length = $null
        try {
            $info = [IO.FileInfo]::new([IO.Path]::Combine($Target, $entry.path))
            if ($info.Exists) { $length = $info.Length }
        } catch { }
        if ($null -eq $length) { if ($null -eq $missing) { $missing = $entry.path }; continue }
        if ($null -ne $entry.size -and $length -ne [long]$entry.size) { if ($null -eq $short) { $short = $entry.path }; continue }
        $written++
    }
    $free = $null
    try { $free = ([IO.DriveInfo]::new([IO.Path]::GetPathRoot([IO.Path]::GetFullPath($Target)))).AvailableFreeSpace } catch { }
    $report = [ordered]@{
        file = if ($null -ne $short) { $short } else { $missing }
        state = if ($null -ne $short) { 'size' } elseif ($null -ne $missing) { 'missing' } else { $null }
        written = $written
        total = $expected.Count
        freeBytes = $free
    }
    $json = $report | ConvertTo-Json -Compress
    [Console]::Out.Write([regex]::Replace($json, '[^\x20-\x7e]', { param($match) '\u{0:x4}' -f [int][char]$match.Value }))
} elseif ($Operation -eq 'abandon') {
    # A first installation that could not publish its staged folder has no
    # previous installation, backup or moved entry to recover. Only then is
    # its receipt removed, so that the installation can be retried.
    $diagnosticStep = 'abandoning_first_installation'
    $transfer = Get-Content -LiteralPath $Receipt -Raw -Encoding UTF8 | ConvertFrom-Json
    if ($transfer.kind -ne 'cage-installation' -or $transfer.backupPath -or @($transfer.moves).Count -or @($transfer.files).Count -or
        @($transfer.directories).Count -or (Test-HasExistingContent $transfer.installPath) -or (Test-HasExistingContent $Target)) {
        throw '安装事务涉及已有文件，回执已保留待核对。'
    }
    $recordPath = $Receipt
    Remove-Record
} else {
    # The payload list comes from this uninstaller's embedded build manifest.
    $diagnosticStep = 'reading_uninstall_manifest'
    $owned = Read-FileManifest $Manifest
    if (!$owned.Count) { throw '卸载文件清单无效，原文件已保留。' }
    $installed = Read-FileManifest (Join-Path $Target $manifestName)
    if ($installed.ContainsKey('Uninstall.exe')) { $owned['Uninstall.exe'] = $installed['Uninstall.exe'] }
    $actual = @(Read-Tree $Target @($owned.Keys) | Where-Object { !($_.Attributes -band [IO.FileAttributes]::ReparsePoint) } | ForEach-Object { Relative-Path $Target $_.FullName })
    $diagnosticStep = 'deleting_verified_program_files'
    foreach ($relative in $owned.Keys) {
        if ($relative -ne $identityName -and $relative -in $actual) { Remove-MatchingFile $Target $relative $owned[$relative] }
    }
    if ($installed.Count) {
        $manifestStream = Open-ReadLocked (Join-Path $Target $manifestName)
        try { $manifestHash = Stream-Hash $manifestStream } finally { $manifestStream.Dispose() }
        Remove-MatchingFile $Target $manifestName $manifestHash
    }
    $directories = @()
    foreach ($relative in $owned.Keys) {
        $directory = Split-Path $relative -Parent
        while ($directory) { $directories += $directory.Replace('\', '/'); $directory = Split-Path $directory -Parent }
    }
    $diagnosticStep = 'removing_program_directories'
    Remove-EmptyDirectories $Target $directories
    # A retained identity lets a later installation reuse this data-bearing folder.
    $remaining = @(Get-ChildItem -LiteralPath $Target -Force | Where-Object Name -ne $identityName)
    if (!$remaining.Count) {
        if ($owned.ContainsKey($identityName)) { Remove-MatchingFile $Target $identityName $owned[$identityName] }
        if (@(Get-ChildItem -LiteralPath $Target -Force).Count -eq 0) { [IO.Directory]::Delete($Target) }
    } else { Write-Output ('用户新增或修改的文件已保留在 ' + $Target) }
}
