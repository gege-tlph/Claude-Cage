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
    # settle: a complete installation, or the removal of this one, follows.
    # When neither version can be made whole, everything personal goes back
    # into the installation folder instead of waiting beside it.
    [switch]$Salvage,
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
    if ($missingProgram) { Write-Output $failure.Exception.Message; exit 3 }
    throw $failure
}
$missingProgram = $false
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
# The folders that the installer unpacks into and keeps the previous
# application in, as Windows names temporary ones.
$temporaryName = '^ns[a-z][0-9a-f]{1,4}\.tmp$'
# A path in a record or a file list that leaves the folder it belongs to.
$foreignPath = '(^/|[\\:]|(^|/)\.\.?(/|$))'
# The path being changed, for the report of a transaction that cannot settle.
$changing = $null
# The record that Join-Records put into the current one, and the folder of
# Set-Aside.
$earlier = $null
$aside = $null
# The installation folder, for Set-Aside: detach has the backup as its target.
$application = [IO.Path]::GetFullPath($(if ($Operation -eq 'detach' -and $Source) { $Source } else { $Target })).TrimEnd([IO.Path]::DirectorySeparatorChar)

function Read-FileManifest([string]$Path) {
    $files = [Collections.Generic.Dictionary[string,string]]::new([StringComparer]::OrdinalIgnoreCase)
    if (!(Test-Path -LiteralPath $Path -PathType Leaf)) { return ,$files }
    if ((Get-Item -LiteralPath $Path -Force).Attributes -band [IO.FileAttributes]::ReparsePoint) { return ,$files }
    try {
        $value = Get-Content -LiteralPath $Path -Raw -Encoding UTF8 | ConvertFrom-Json
        if ($value.version -ne 1) { throw 'Unknown installation manifest version.' }
        foreach ($entry in $value.files) {
            if (!$entry.path -or $entry.path -match $foreignPath -or $entry.sha256 -notmatch '^[a-fA-F0-9]{64}$' -or $files.ContainsKey($entry.path)) {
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
            Remove-Folder $directory.FullName
        }
    }
}

# Deletes an empty folder. Windows refuses one with the read-only attribute,
# which a folder copied back from a backup, or a customized one, can have.
function Remove-Folder([string]$Path) {
    $folder = [IO.DirectoryInfo]$Path
    if ($folder.Attributes -band [IO.FileAttributes]::ReadOnly) { $folder.Attributes = $folder.Attributes -band (-bnot [IO.FileAttributes]::ReadOnly) }
    [IO.Directory]::Delete($Path)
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

# What lies where an entry of the installation belongs, made since by another
# program or the user, goes into Cage-preserved-files.
function Set-Aside([string]$Path) {
    if (!$script:aside -or (Get-Item -LiteralPath (Join-Path $script:aside (Split-Path $Path -Leaf)) -Force -ErrorAction SilentlyContinue)) {
        $script:aside = Join-Path $application ('Cage-preserved-files/late-' + [guid]::NewGuid().ToString('N'))
        [IO.Directory]::CreateDirectory($script:aside) | Out-Null
    }
    Move-Entry $Path (Join-Path $script:aside (Split-Path $Path -Leaf))
}

# Moves an entry to its place in the installation folder, whatever is there.
# A folder that stays in place is never the one that makes room.
function Put-Entry([string]$From, [string]$To, [string[]]$Kept) {
    $present = Get-Item -LiteralPath $To -Force -ErrorAction SilentlyContinue
    if ($present -and (Split-Path $To -Leaf) -in $Kept) { Set-Aside $From; return }
    if ($present -and (Split-Path $To -Leaf) -eq 'Cage-preserved-files' -and [IO.Directory]::Exists($From) -and [IO.Directory]::Exists($To)) {
        # Both hold what was preserved, below names that are unique.
        foreach ($entry in @(Get-ChildItem -LiteralPath $From -Force)) { Put-Entry $entry.FullName (Join-Path $To $entry.Name) }
        [IO.Directory]::Delete($From)
        return
    }
    if ($present) { Set-Aside $To }
    Move-Entry $From $To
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
    [byte[]]$bytes = $encoding.GetPreamble() + $encoding.GetBytes(($Value | ConvertTo-Json -Depth 12))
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
    if ('CageVerifiedFile' -as [type]) { [CageVerifiedFile]::WriteOut($Root, $Paths); return }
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
    if ($script:earlier) {
        # The older one that this record took in (Join-Records) is next.
        $done = $script:recordPath
        Write-Record ($Receipt + $earlySuffix) $script:earlier
        $script:earlier = $null
        if ($done -eq $Receipt + $earlySuffix) { return }
        $script:recordPath = $done
    }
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
# the stage. The record says before the first of them moves that they may have
# moved, and again after the last; in between, and after an interruption,
# where an entry is tells. One record for each entry took a minute with some
# hundred files in the installation folder.
function Move-Personal($Transfer, [string]$Way, [string]$FromRoot, [string]$ToRoot, [switch]$Settling) {
    $moves = @($Transfer.moves)
    $find = { param($path) [bool](Get-Item -LiteralPath $path -Force -ErrorAction SilentlyContinue) }
    if ($Way -eq 'move') {
        $waiting = @()
        foreach ($entry in $moves) {
            $there = & $find (Join-Path $FromRoot $entry.path)
            $arrived = $entry.state -in @('moving','moved') -and (& $find (Join-Path $ToRoot $entry.destination))
            # Both: somebody made the one here again after the other had moved.
            if ($arrived) { $entry.state = 'moved' }
            elseif ($there) { $waiting += $entry; $entry.state = 'moving' }
            elseif ($entry.state -ne 'moved') { $entry.state = 'absent' }
        }
        if (!$waiting.Count) { if ($moves.Count) { Save-Transfer $Transfer }; return }
        Save-Transfer $Transfer
        foreach ($entry in $waiting) {
            $from = Join-Path $FromRoot $entry.path
            $to = Join-Path $ToRoot $entry.destination
            try {
                if ($Settling -and (& $find $to)) { Move-Entry $to (Join-Path $FromRoot ('late-' + [guid]::NewGuid().ToString('N'))) }
                [IO.Directory]::CreateDirectory((Split-Path $to -Parent)) | Out-Null
                $script:changing = $from
                if (!(& $find $from)) { $entry.state = 'absent'; continue }
                Move-Entry $from $to
                $entry.state = 'moved'
            } catch {
                $failure = $_
                foreach ($other in $waiting) { if ($other.state -eq 'moving') { $other.state = 'prepared' } }
                $entry.state = 'failed'
                Save-TransferIfRoom $Transfer
                throw $failure
            }
        }
        Save-Transfer $Transfer
        return
    }
    $changed = $false
    [Array]::Reverse($moves)
    foreach ($entry in $moves) {
        if ($entry.state -notin @('moving','moved')) { Remove-RecoveryFolders $FromRoot $entry.destination; continue }
        $from = Join-Path $FromRoot $entry.destination
        $to = Join-Path $ToRoot $entry.path
        $there = & $find $to
        $changed = $true
        if ($there -and ($entry.state -eq 'moving' -or !(& $find $from))) { $entry.state = 'restored' }
        elseif (!(& $find $from)) {
            if (!$Settling) { throw ('待恢复的个人文件无法定位，回执已保留：' + $entry.path) }
            $entry.state = 'absent'
        } else {
            if ($there) { Set-Aside $to }
            [IO.Directory]::CreateDirectory((Split-Path $to -Parent)) | Out-Null
            Move-Entry $from $to
            $entry.state = 'restored'
        }
        Remove-RecoveryFolders $FromRoot $entry.destination
    }
    if ($changed) { Save-TransferIfRoom $Transfer }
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
# hold no user data and need no recovery; only then may that folder remain, as
# may one with nothing but empty folders in it.
# Another process may hold a verified and deleted file open with delete
# sharing: it stays listed and blocks the move, but opening it is denied while
# its deletion is pending. Any other file that cannot be read keeps the receipt.
function Test-OnlyProgramFiles([string]$Root, $Files, $PendingDeletions) {
    $owned = @{}
    foreach ($entry in $Files) { $owned[$entry.path] = $entry.sha256 }
    foreach ($item in Read-Tree $Root $null) {
        if ($item.Attributes -band [IO.FileAttributes]::ReparsePoint) { return $false }
        if ($item.PSIsContainer) { continue }
        $relative = Relative-Path $Root $item.FullName
        if (!$owned.ContainsKey($relative)) { return $false }
        try { $stream = Open-ReadLocked $item.FullName }
        catch [UnauthorizedAccessException] {
            if (!$PendingDeletions.Contains([IO.Path]::GetFullPath($item.FullName))) { return $false }
            continue
        } catch { return $false }
        try { if ((Stream-Hash $stream) -ne $owned[$relative]) { return $false } } finally { $stream.Dispose() }
    }
    return $true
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

# Security software can take a program of the new version away after it was
# unpacked. The previous version stays then: without one of these the App does
# not open, and without Cage.exe not even its shortcut works. The exit code 3
# tells the installer.
function Confirm-Programs([string]$Root) {
    $listed = Read-FileManifest (Join-Path $Root $manifestName)
    foreach ($path in @($launcherName, $identityName, 'resources/cage.exe')) {
        if (!$listed.ContainsKey($path) -or [IO.File]::Exists((Join-Path $Root $path))) { continue }
        $script:missingProgram = $true
        throw ('新版的程序文件不见了，可能被安全软件拿走：' + (Join-Path $Root $path))
    }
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
    # The new version is in place: an empty folder of the old one that cannot
    # be deleted does not keep it from opening.
    try { Remove-EmptyDirectories $Previous $Transfer.directories } catch { if ((Win32-Code $_) -notin @(5, 32, 33, 145)) { throw } }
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
    try { Remove-Folder $Path; return $true }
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
        # What has not left the backup did not arrive: its name in the
        # installation folder was given again since.
        if ($entry.state -in @('moving','moved') -and !($Transfer.backupPath -and
            (Get-Item -LiteralPath (Join-Path $Transfer.backupPath $entry.path) -Force -ErrorAction SilentlyContinue))) { $null = $personal.Add(($entry.destination -split '/')[0]) }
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
# later run finds done or not done. With -KeepStage the stage stays complete.
function Restore-Previous([string]$Application, $Transfer, [string]$Stage, [string]$Backup, [switch]$KeepStage) {
    # Cage.exe leaves the backup last. Once that is empty everything is back,
    # and what has the name of a new entry is the user's.
    if (!$Transfer.backupPath -or (Entry-Names $Backup).Count) {
        foreach ($name in @(Arrived-Entries $Application $Transfer)) {
            [IO.Directory]::CreateDirectory($Stage) | Out-Null
            Move-Entry (Join-Path $Application $name) (Join-Path $Stage $name)
        }
    }
    $installed = Join-Path $Application $launcherName
    $previousLauncher = $null
    if ($Backup) { Move-Personal $Transfer 'restore' $Stage $Backup -Settling }
    if ($Backup -and [IO.Directory]::Exists($Backup)) {
        [IO.Directory]::CreateDirectory($Application) | Out-Null
        $partial = Join-Path $Backup ($launcherName + '.copying')
        if (Test-Path -LiteralPath $partial) { [IO.File]::Delete($partial) }
        foreach ($name in (Entry-Names $Backup)) {
            if ($name -eq $launcherName) { $previousLauncher = Join-Path $Backup $name; continue }
            Put-Entry (Join-Path $Backup $name) (Join-Path $Application $name) (Kept-Names $Transfer)
        }
    }
    if ($previousLauncher) {
        $previousHash = File-Hash $previousLauncher
        $presentHash = File-Hash $installed
        if ($presentHash -eq $previousHash) {
            $staged = Join-Path $Stage $launcherName
            if ($KeepStage -and [IO.Directory]::Exists($Stage) -and !(Test-Path -LiteralPath $staged)) { Move-Entry $previousLauncher $staged }
            else { $script:changing = $previousLauncher; [IO.File]::Delete($previousLauncher) }
        }
        else {
            if ($script:recordPath -eq $Receipt) {
                $Transfer | Add-Member -NotePropertyName launcher -NotePropertyValue @{previous = $previousHash; next = $presentHash} -Force
                Save-TransferIfRoom $Transfer
                Rename-Record ($Receipt + $earlySuffix)
            }
            if ($KeepStage -and $presentHash -and [IO.Directory]::Exists($Stage)) { Copy-Launcher $installed (Join-Path $Stage $launcherName) }
            Replace-File $previousLauncher $installed
        }
    } elseif ($KeepStage -and $Transfer.launcher -and !$Transfer.launcher.previous -and (Test-Path -LiteralPath $installed -PathType Leaf) -and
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
    if (![IO.Directory]::Exists($stage)) { return }
    $listed = Read-FileManifest (Join-Path $stage $manifestName)
    $held = [Collections.Generic.HashSet[string]]::new([StringComparer]::OrdinalIgnoreCase)
    # Security software reads what was just unpacked, for some seconds.
    for ($attempt = 1; $attempt -le 30; $attempt++) {
        $paths = if ($attempt -eq 1) { @($listed.Keys) } else { @($held) }
        $held.Clear()
        foreach ($path in $paths) {
            try { Remove-MatchingFile $stage $path $listed[$path] } catch { if ((Win32-Code $_) -notin @(5, 32, 33)) { throw }; $null = $held.Add($path) }
        }
        if (!$held.Count) { break }
        Start-Sleep -Milliseconds 100
    }
    $folders = Directory-Paths (@($listed.Keys) + @($Transfer.moves | ForEach-Object { $_.destination } | Where-Object { $_ }))
    if (Test-Path -LiteralPath (Join-Path $Application $identityName) -PathType Leaf) {
        $late = Join-Path $Application ('Cage-preserved-files/late-' + [guid]::NewGuid().ToString('N'))
        $pending = [Collections.Generic.Queue[string]]::new()
        $pending.Enqueue($stage)
        while ($pending.Count) {
            foreach ($entry in @(Get-ChildItem -LiteralPath $pending.Dequeue() -Force)) {
                $relative = Relative-Path $stage $entry.FullName
                if ($relative -eq $manifestName -or $held.Contains($relative)) { continue }
                if ($entry.PSIsContainer -and !($entry.Attributes -band [IO.FileAttributes]::ReparsePoint) -and $folders.Contains($relative)) { $pending.Enqueue($entry.FullName); continue }
                # A program file that did not reach the disk.
                if (!$entry.PSIsContainer -and !$entry.Length -and $listed.ContainsKey($relative)) { [IO.File]::Delete($entry.FullName); continue }
                $destination = Join-Path $late $relative
                [IO.Directory]::CreateDirectory((Split-Path $destination -Parent)) | Out-Null
                Move-Entry $entry.FullName $destination
            }
        }
        if ([IO.Directory]::Exists($late)) { Write-Host ('安装期间变化的文件已保留在 ' + $late) }
    }
    try { Remove-EmptyDirectories $stage ([string[]]@($folders | Where-Object { $_ })) } catch { if ((Win32-Code $_) -notin @(5, 32, 33)) { throw } }
    if (!@(Get-ChildItem -LiteralPath $stage -Force | Where-Object Name -ne $manifestName).Count) {
        $list = Join-Path $stage $manifestName
        try { if (Test-Path -LiteralPath $list) { Remove-MatchingFile $stage $manifestName (File-Hash $list) } } catch { if ((Win32-Code $_) -notin @(5, 32, 33)) { throw } }
        if (!(Test-Path -LiteralPath $list) -and (Remove-EmptyFolder $stage)) { return }
    }
    # Only verified program files are left, held by another program. That
    # keeps nothing from working: the next installation deletes them, by the
    # same note that the installer makes of the folder it unpacks into.
    Write-Host ('暂存文件夹里还有文件，已留下：' + $stage)
    $others = @(Read-Tree $stage $null | Where-Object {
        $relative = Relative-Path $stage $_.FullName
        (!$_.PSIsContainer -or $_.Attributes -band [IO.FileAttributes]::ReparsePoint) -and $relative -ne $manifestName -and !$held.Contains($relative)
    })
    if ((Split-Path $stage -Leaf) -match $temporaryName -and !$others.Count) {
        try { [IO.File]::WriteAllText(($Target + '.cage-stage.txt'), $stage, [Text.UnicodeEncoding]::new($false, $false)) } catch { }
    }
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

# The updater's rollback installs a copy of the previous version from
# <installation>.restore-<id>. The version it replaces did not start, so the
# rollback is carried on rather than undone while that copy is whole.
function Test-Rollback([string]$Stage, [string]$Installed = $Target) { return $Stage -and (Test-RollbackName (Split-Path $Stage -Leaf) 'restore' $Installed) }

function Test-RollbackName([string]$Name, [string]$Kind, [string]$Installed = $Target) {
    $prefix = (Split-Path $Installed -Leaf) + '.' + $Kind + '-'
    $id = [guid]::Empty
    return $Name.StartsWith($prefix, [StringComparison]::OrdinalIgnoreCase) -and [guid]::TryParse($Name.Substring($prefix.Length), [ref]$id)
}

# Whether the record describes this installation. The folders lie beside each
# other and the record: when the folder around them has another name by now, or
# its drive another letter, they are looked for where the record is.
function Resolve-Record($Transfer, [string]$Path) {
    $parent = Split-Path $Target -Parent
    $recorded = $parent
    if ($Transfer.kind -cne 'cage-installation' -or $Transfer.version -ne 1 -or !$Transfer.stagePath) { Stop-Settling 'unclear' $Path '安装回执不属于这个安装目录，已保留。' }
    # .NET takes these apart also when their drive does not exist.
    $full = { param($value) if ([IO.Path]::IsPathRooted([string]$value)) { [IO.Path]::GetFullPath([string]$value).TrimEnd([IO.Path]::DirectorySeparatorChar) } }
    if ($Transfer.installPath) {
        $installed = & $full $Transfer.installPath
        if (!$installed -or [IO.Path]::GetFileName($installed) -ne (Split-Path $Target -Leaf)) { Stop-Settling 'unclear' $Path '安装回执不属于这个安装目录，已保留。' }
        $recorded = [IO.Path]::GetDirectoryName($installed)
        $Transfer.installPath = $Target
    }
    foreach ($field in @(@('stagePath', 'restore'), @('backupPath', 'failed'))) {
        $name = $field[0]
        if (!$Transfer.$name) { continue }
        $folder = & $full $Transfer.$name
        $leaf = if ($folder) { [IO.Path]::GetFileName($folder) }
        # Beside the installation can be the user's own folders.
        if (!$folder -or [IO.Path]::GetDirectoryName($folder) -ne $recorded -or !($leaf -match $temporaryName -or (Test-RollbackName $leaf $field[1]))) {
            Stop-Settling 'unclear' ([string]$Transfer.$name) '安装回执记录的文件夹无效，已保留。'
        }
        $Transfer.$name = Join-Path $parent $leaf
        $item = Get-Item -LiteralPath $Transfer.$name -Force -ErrorAction SilentlyContinue
        if ($item -and (!$item.PSIsContainer -or $item.Attributes -band [IO.FileAttributes]::ReparsePoint)) { Stop-Settling 'unclear' $Transfer.$name '安装回执记录的文件夹无效，已保留。' }
    }
    if ($Transfer.stagePath -eq $Transfer.backupPath) { Stop-Settling 'unclear' $Path '安装回执记录的文件夹无效，已保留。' }
    $paths = @(@($Transfer.files) + @($Transfer.stageChanged) + @($Transfer.moves) | ForEach-Object { if ($_) { [string]$_.path } }) +
        @(@($Transfer.moves) | ForEach-Object { if ($_) { [string]$_.destination } }) + @(@($Transfer.directories) + @($Transfer.stageEntries) | Where-Object { $_ })
    foreach ($relative in $paths) { if (!$relative -or $relative -match $foreignPath) { Stop-Settling 'unclear' $Path '安装回执中的文件路径无效，已保留。' } }
}

function New-FileMap { return ,[Collections.Generic.Dictionary[string,string]]::new([StringComparer]::OrdinalIgnoreCase) }

# The files that make each of the two versions whole, as prepare found them:
# their digests, or '' when only being there counts. A file that the user had
# changed, or that was missing already, does not make a version damaged.
function Previous-Files($Transfer) {
    $files = New-FileMap
    foreach ($entry in @($Transfer.files)) { if ($entry) { $files[$entry.path] = $entry.sha256 } }
    foreach ($entry in @($Transfer.moves)) { if ($entry -and ($entry.program -or (!$Transfer.launcher -and $entry.path -eq $launcherName))) { $files[$entry.path] = '' } }
    if ($Transfer.launcher) {
        if ($Transfer.launcher.previous) { $files[$launcherName] = $Transfer.launcher.previous } else { $null = $files.Remove($launcherName) }
    }
    return ,$files
}

# Nothing when the list of the staged version is gone.
function Staged-Files($Transfer) {
    $list = Join-Path $Transfer.stagePath $manifestName
    if (!(Test-Path -LiteralPath $list -PathType Leaf)) {
        $list = Join-Path $Target $manifestName
        $hash = File-Hash $list
        $previous = @($Transfer.files | Where-Object { $_.path -eq $manifestName } | ForEach-Object { $_.sha256 })
        # Up to 0.3.4 the record does not say which list this is. Two versions
        # with the same list differ in nothing; without a backup folder the
        # previous one has come back.
        $known = if ($Transfer.stageList) { $hash -eq $Transfer.stageList } else { !$previous.Count -or $hash -ne $previous[0] -or (Test-HasExistingContent $Transfer.backupPath) }
        if (!$hash -or !$known) { return $null }
    }
    $files = Read-FileManifest $list
    if (!$files.Count) { return $null }
    foreach ($entry in @($Transfer.stageChanged)) {
        if (!$entry) { continue }
        if ($entry.sha256) { $files[$entry.path] = $entry.sha256 } else { $null = $files.Remove($entry.path) }
    }
    if ($Transfer.launcher) {
        # A version that nothing can start is never whole.
        if (!$Transfer.launcher.next) { return $null }
        $files[$launcherName] = $Transfer.launcher.next
    } elseif (!$files.ContainsKey($launcherName)) { $files[$launcherName] = '' }
    $files[$manifestName] = File-Hash $list
    return ,$files
}

# Where a file of a version is now. A top-level entry is in the backup or the
# stage until it has moved, whatever else has its name in the installation.
function File-Places($Transfer, [string]$Path, [bool]$Staged, $Names, $Moves) {
    $away = if ($Staged) { $Transfer.stagePath } else { $Transfer.backupPath }
    if ($Path -eq $launcherName) { if ($away) { Join-Path $away $Path }; Join-Path $Target $Path; return }
    $entry = if (!$Staged) { $Moves[$Path] }
    if ($entry -and $entry.state -in @('moving','moved')) {
        Join-Path $Transfer.backupPath $Path; Join-Path $Transfer.stagePath $entry.destination; Join-Path $Target $entry.destination
    }
    if ($away -and $Names.Contains(($Path -split '/')[0])) { Join-Path $away $Path } else { Join-Path $Target $Path }
}

# Reads also what another program has open for writing.
function Content-Hash([IO.FileInfo]$File) {
    $script:changing = $File.FullName
    for ($attempt = 1; ; $attempt++) {
        try {
            $stream = [IO.File]::Open($File.FullName, [IO.FileMode]::Open, [IO.FileAccess]::Read, ([IO.FileShare]::ReadWrite -bor [IO.FileShare]::Delete))
            try { return (Stream-Hash $stream) } finally { $stream.Dispose() }
        } catch { if ($attempt -ge 10 -or (Win32-Code $_) -notin @(5, 32, 33)) { throw } }
        Start-Sleep -Milliseconds 100
    }
}

# A file that Windows had not written out when the power went.
function Test-Blank([IO.FileInfo]$File) {
    if (!$File.Length) { return $true }
    $stream = [IO.File]::Open($File.FullName, [IO.FileMode]::Open, [IO.FileAccess]::Read, ([IO.FileShare]::ReadWrite -bor [IO.FileShare]::Delete))
    try {
        $bytes = New-Object byte[] 4096
        $count = $stream.Read($bytes, 0, $bytes.Length)
        for ($index = 0; $index -lt $count; $index++) { if ($bytes[$index]) { return $false } }
        return $true
    } finally { $stream.Dispose() }
}

# Whether the installation folder's entry of a name is this version's, by what
# the other two folders hold: an entry moves in one step.
function Test-Own([string]$Name, [bool]$Staged, $Away, $Other, $OtherNames) {
    if ($Away.Contains($Name)) { return $false }
    # The other version's entry went to its folder, or it never had one.
    return $Other.Contains($Name) -or !$OtherNames.Contains($Name)
}

# Whether all files of a version are there, in whichever of the three folders:
# the first that is not, and what the others look like, for Confirm-Installed.
# Since prepare the user may have changed a file that is no program.
function Find-Version($Transfer, $Files, $Other, [bool]$Staged, [bool]$Tolerant) {
    $found = @{whole = $false; missing = $launcherName; files = $Files; seen = @{}; installed = [Collections.Generic.HashSet[string]]::new([StringComparer]::OrdinalIgnoreCase)}
    if ($null -eq $Files) { $found.missing = $manifestName; return $found }
    $names = Entry-Names $(if ($Staged) { $Transfer.stagePath } else { $Transfer.backupPath })
    $otherNames = Entry-Names $(if ($Staged) { $Transfer.backupPath } else { $Transfer.stagePath })
    $otherHad = [Collections.Generic.HashSet[string]]::new([StringComparer]::OrdinalIgnoreCase)
    $listed = if ($null -ne $Other) { @($Other.Keys) }
    foreach ($path in @($listed) + $(if ($Staged) { @($Transfer.moves | ForEach-Object { $_.path }) + @($Transfer.directories) } else { @($Transfer.stageEntries) })) { if ($path) { $null = $otherHad.Add(($path -split '/')[0]) } }
    # With its own folder empty and its list in the installation folder, every
    # entry of the version is there.
    $all = !$names.Count -and $Files[$manifestName] -and (File-Hash (Join-Path $Target $manifestName)) -eq $Files[$manifestName]
    $moves = @{}
    foreach ($entry in @($Transfer.moves)) { if ($entry) { $moves[$entry.path] = $entry } }
    $places = @{}
    foreach ($path in $Files.Keys) {
        $places[$path] = @(File-Places $Transfer $path $Staged $names $moves | ForEach-Object { [IO.FileInfo]$_ } | Where-Object { $_.Exists })
        if ($places[$path].Count) { continue }
        if ($Tolerant -and $path -notin @($launcherName, $identityName, 'resources/cage.exe')) { continue }
        $found.missing = $path
        return $found
    }
    foreach ($path in $Files.Keys) {
        $match = $null
        $top = ($path -split '/')[0]
        foreach ($file in $places[$path]) {
            $installed = $file.FullName -eq [IO.Path]::GetFullPath((Join-Path $Target $path))
            $hash = Content-Hash $file
            if ($path -eq $manifestName -and $hash -ne $Files[$path]) {
                # Written again by a later prepare, it can still be the same list.
                $list = Read-FileManifest $file.FullName
                if (!$list.Count -or @($list.Keys | Where-Object { $_ -ne $launcherName -and $Files.ContainsKey($_) -and $Files[$_] -and $Files[$_] -ne $list[$_] }).Count) { continue }
            } elseif ($hash -ne $Files[$path]) {
                # Cage.exe is exchanged by itself, before all others.
                $own = !$installed -or $all -or ($path -ne $launcherName -and (Test-Own $top $Staged $names $otherNames $otherHad))
                if (!$own -and $null -ne $Other -and $Other.ContainsKey($path) -and $Other[$path] -eq $hash) { continue }
                if ($Files[$path] -and (($path -match '\.(exe|dll|sys)$' -and !$Tolerant) -or $path -eq $identityName -or (Test-Blank $file))) { continue }
            }
            $match = $file
            if ($installed) { $null = $found.installed.Add($top) }
            break
        }
        if (!$match) { if ($places[$path].Count) { $found.missing = $path; return $found }; continue }
        $found.seen[$path] = [string]$match.Length + '/' + $match.LastWriteTimeUtc.Ticks
    }
    $found.whole = $true
    return $found
}

# Before anything is deleted: the version that settling chose is in the
# installation folder, file by file.
function Confirm-Installed($Version) {
    foreach ($path in $Version.seen.Keys) {
        $file = [IO.FileInfo](Join-Path $Target $path)
        if ($file.Exists -and $Version.seen[$path] -eq ([string]$file.Length + '/' + $file.LastWriteTimeUtc.Ticks)) { continue }
        # Written to in this moment: only a program must still be the same.
        if ($file.Exists -and ($path -notmatch '\.(exe|dll|sys)$' -or (Content-Hash $file) -eq $Version.files[$path])) { continue }
        Stop-Settling 'failed' $file.FullName '安装目录里的版本还不完整，相关文件夹和回执都已保留。'
    }
}

# Completes the transaction from any point: what is left of the previous
# version goes to the backup, the personal entries and the staged version into
# the installation folder.
function Complete-Staged($Transfer, $Version) {
    $stage = $Transfer.stagePath
    $backup = $Transfer.backupPath
    if (Test-HasExistingContent $stage) {
        if ($backup) {
            [IO.Directory]::CreateDirectory($backup) | Out-Null
            $arrived = @(Arrived-Entries $Target $Transfer) + @($Version.installed)
            Enter-Launcher $Target $stage $backup
            Rename-Record $Receipt
            foreach ($name in (Entry-Names $Target)) {
                if ($name -eq $launcherName -or $name -in $arrived -or $name -in (Kept-Names $Transfer)) { continue }
                $destination = Join-Path $backup $name
                # Made since by another program: Clear-Previous keeps it.
                if (Get-Item -LiteralPath $destination -Force -ErrorAction SilentlyContinue) { $destination = Join-Path $backup ('late-' + [guid]::NewGuid().ToString('N')) }
                Move-Entry (Join-Path $Target $name) $destination
            }
            Move-Personal $Transfer 'move' $backup $stage -Settling
        }
        [IO.Directory]::CreateDirectory($Target) | Out-Null
        foreach ($name in (Entry-Names $stage)) { Put-Entry (Join-Path $stage $name) (Join-Path $Target $name) (Kept-Names $Transfer) }
    }
    $null = Remove-EmptyFolder $stage
    Confirm-Installed $Version
    if ($backup -and [IO.Directory]::Exists($backup)) { Clear-Previous $Transfer $backup -Settling } else { Remove-Record }
}

# Two records: the one with the second name is older, from a version after
# 0.3.4, and one up to 0.3.4 has worked on the folder since. The later one
# takes the other in, so that no name is needed twice, and brings it back when
# it is done (Remove-Record).
function Join-Records {
    $early = $Receipt + $earlySuffix
    if (!(Test-Path -LiteralPath $Receipt) -or !(Test-Path -LiteralPath $early)) { return }
    try {
        $later = [IO.File]::ReadAllText($Receipt, [Text.Encoding]::UTF8).TrimStart([char]0xFEFF) | ConvertFrom-Json
        $older = [IO.File]::ReadAllText($early, [Text.Encoding]::UTF8).TrimStart([char]0xFEFF) | ConvertFrom-Json
    } catch { return }
    if (!$later -or !$older) { return }
    $later | Add-Member -NotePropertyName earlier -NotePropertyValue $older -Force
    Write-Record $Receipt $later
    $script:changing = $early
    [IO.File]::Delete($early)
}

# Completes or undoes what an interrupted transaction left, by its record and
# by what the three folders hold. A rollback, and a new version that is all in
# the installation folder, are completed; otherwise the previous version comes
# back. Whichever it is must be whole, or it is the other one's turn. When
# neither is, nothing changes: a new installation brings the files. Running it
# again after another interruption carries on. Returns which version the
# folder has now: previous, installed, or damaged.
function Settle-Record([string]$Path) {
    $script:recordPath = $Path
    $script:changing = $Path
    $script:earlier = $null
    $text = [IO.File]::ReadAllText($Path, [Text.Encoding]::UTF8)
    $transfer = $null
    try { $transfer = $text.TrimStart([char]0xFEFF) | ConvertFrom-Json } catch { }
    if (!$transfer) {
        # Up to 0.3.4 a power cut could empty the record. A whole program
        # still opens; its record is set aside with the folders it named.
        if (!(Find-Installed).whole) { Stop-Settling 'unreadable' $Path '安装回执无法读取，已保留。' }
        Rename-Record ($Path + '.' + [guid]::NewGuid().ToString('N') + '.bak')
        return 'installed'
    }
    Resolve-Record $transfer $Path
    $script:earlier = $transfer.earlier
    $early = $Path -ne $Receipt
    $rollback = Test-Rollback $transfer.stagePath
    $previousFiles = Previous-Files $transfer
    $stagedFiles = Staged-Files $transfer
    $openable = Test-Path -LiteralPath (Join-Path $Target $launcherName) -PathType Leaf
    # Without a Cage.exe before there is no version to go back to, once the
    # staged one has brought its own.
    $nothing = !$previousFiles.ContainsKey($launcherName)
    $forward = if ($nothing) { $openable } else { $Direction -ne 'back' -and ($rollback -or $transfer.phase -eq 'cleaning' -or (!$early -and !(Test-HasExistingContent $transfer.stagePath))) }
    $chosen = $null
    $missing = $null
    # Another installation has replaced both versions since, by a version that
    # does not know the second name of the record.
    $outdated = $false
    foreach ($staged in @($forward, !$forward)) {
        if ($staged) { $version = Find-Version $transfer $stagedFiles $previousFiles $true ($rollback -and $null -eq $transfer.stageChanged) }
        elseif ($nothing -and $openable) { $version = @{whole = $false; missing = $launcherName} }
        else { $version = Find-Version $transfer $previousFiles $stagedFiles $false $false }
        if ($version.whole) { $chosen = $version; break }
        if (!$missing) { $missing = $version.missing }
        if (!$staged -and $early -and (Find-Installed).whole) { $outdated = $true; break }
    }
    if (!$chosen -and !$outdated -and $transfer.phase -eq 'cleaning') {
        # Nothing leads back any more. The new version opens without a file
        # that is no part of the start, and says itself what it misses.
        $staged = $true
        $version = Find-Version $transfer $stagedFiles $previousFiles $true $true
        if ($version.whole) { $chosen = $version }
    }
    if ($chosen -and $staged) {
        try {
            Complete-Staged $transfer $chosen | Out-Null
            if ($rollback) { return 'previous' } else { return 'installed' }
        } catch {
            # What the user can clear away is worth another try. Anything else
            # leaves the version that a rollback replaces, if it still can.
            if (!$rollback -or (Settling-Cause $_) -ne 'failed') { throw }
            $failure = $_
            $chosen = Find-Version $transfer $previousFiles $stagedFiles $false $false
            if (!$chosen.whole) { throw $failure }
            $script:settlingCause = $null
        }
    }
    $damaged = $null
    if ($outdated) {
        # Its Cage.exe is all that had moved.
        if ($transfer.backupPath -and [IO.Directory]::Exists($transfer.backupPath)) {
            Remove-MatchingFile $transfer.backupPath $launcherName ([string]$transfer.launcher.previous)
            $null = Remove-EmptyFolder $transfer.backupPath
        }
    } elseif ($chosen) {
        Restore-Previous $Target $transfer $transfer.stagePath $transfer.backupPath -KeepStage:$rollback
        Confirm-Installed $chosen
    } else {
        $damaged = Join-Path $Target $missing.Replace('/', [IO.Path]::DirectorySeparatorChar)
        $script:changing = $damaged
        if (!$Salvage) { return 'damaged' }
        Restore-Previous $Target $transfer $transfer.stagePath $transfer.backupPath -KeepStage:$rollback
        # The next installation takes the folder for its own by this.
        # Its user may have deleted that folder.
        [IO.Directory]::CreateDirectory($Target) | Out-Null
        $identity = Join-Path $Target $identityName
        if (!(Test-Path -LiteralPath $identity)) { [IO.File]::WriteAllText($identity, 'io.github.lee-xeo.claude-cage') }
    }
    if ($transfer.backupPath -and (Test-HasExistingContent $transfer.backupPath)) { Stop-Settling 'unclear' $transfer.backupPath '旧目录中仍有文件，已保留。' }
    if (!$rollback) { Remove-Stage $Target $transfer }
    Remove-Record
    if ($damaged) { $script:changing = $damaged; return 'damaged' }
    if ($rollback -and !$outdated) { return 'installed' }
    return 'previous'
}

# Whether the installation folder has a whole version by its own list.
function Find-Installed {
    $files = Read-FileManifest (Join-Path $Target $manifestName)
    if (!$files.Count) { $files = $null }
    return (Find-Version ([pscustomobject]@{stagePath = $null; backupPath = $null; moves = @(); files = @()}) $files $null $false $false)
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
        if (!$relative -or $relative -match $foreignPath) { throw '回执中的目录无效。' }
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
                # Changed by the user, or in an application without a list: the
                # previous version is not whole without it.
                $moves.Add(@{path = $relative; destination = (Preserved-Destination $relative $programContent); directory = $false; state = 'prepared'; program = ($previous.ContainsKey($relative) -or !$previous.Count)})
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
    $launcher.next = if ($current.ContainsKey($launcherName) -and !$LegacyTarget) { $current[$launcherName] } else { File-Hash (Join-Path $Target $launcherName) }
    $entries = @(Entry-Names $Target | ForEach-Object { $_ })
    # What the staged version lacks, and in the updater's copy of an installed
    # one also what the user had changed: it is whole without that.
    $changed = @(foreach ($path in $current.Keys) {
        if (![IO.File]::Exists((Join-Path $Target $path))) { @{path = $path; sha256 = $null}; continue }
        if (!$LegacyTarget) { continue }
        $hash = File-Hash (Join-Path $Target $path)
        if ($hash -ne $current[$path]) { @{path = $path; sha256 = $hash} }
    })
    if (!$Source -or !(Test-Rollback $Target $Source)) { Confirm-Programs $Target }
    $record = @{kind = 'cage-installation'; version = 1; installPath = $Source; stagePath = $Target; backupPath = $Backup; files = @($transfers); directories = $directories; moves = @($moves); keepInPlace = @($KeepInPlace)
        stageEntries = $entries; stageList = (File-Hash (Join-Path $Target $manifestName)); stageChanged = $changed; launcher = $launcher}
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
    $transfer = Read-Transfer
    if (!(Test-Rollback $transfer.stagePath)) { Confirm-Programs $Target }
    Clear-Previous $transfer $Source
} elseif ($Operation -eq 'detach') {
    # Source is the installation folder, Target the new backup folder.
    $diagnosticStep = 'detaching_previous_application'
    $transfer = Read-Transfer
    if ($transfer.kind -ne 'cage-installation' -or !$Source) { throw '安装事务回执无效，原安装目录已保留。' }
    if (Test-HasExistingContent $Target) { throw '备份目录已存在，原安装目录已保留。' }
    $Source = [IO.Path]::GetFullPath($Source).TrimEnd([IO.Path]::DirectorySeparatorChar)
    $stage = [string]$transfer.stagePath
    if (!(Test-Rollback $stage $Source)) { Confirm-Programs $stage }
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
        Join-Records
        # Completing one record can bring back the older one that it took in.
        for ($count = 0; $count -lt 4; $count++) {
            $name = @($Receipt, ($Receipt + $earlySuffix)) | Where-Object { Test-Path -LiteralPath $_ } | Select-Object -First 1
            if (!$name) { break }
            $settled = Settle-Record $name
            if ($outcome -ne 'installed' -or $settled -eq 'damaged') { $outcome = $settled }
            if ($settled -eq 'damaged' -and !$Salvage) { break }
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
    if ($stage -and (Split-Path $stage -Leaf) -match $temporaryName -and [IO.Path]::IsPathRooted($stage) -and [IO.Path]::GetFullPath($stage) -eq $stage -and (Split-Path $stage -Parent) -eq $parent) {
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
