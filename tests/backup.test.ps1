#Requires -Version 7.4
# Negative restore checks use synthetic files only. No Docker or active project is required.
$ErrorActionPreference='Stop'
$scriptPath=Join-Path $PSScriptRoot '../scripts/backup.ps1'
$root=[IO.Directory]::CreateTempSubdirectory('docmind-backup-test-').FullName
$files=New-Item -ItemType Directory -Path "$root/files"
$id=[guid]::NewGuid().ToString()
$file=Join-Path $files.FullName $id
$dump=Join-Path $root 'db.dump'
[IO.File]::WriteAllText($file,'test')
[IO.File]::WriteAllText($dump,'fixture')
$entry=[ordered]@{id=$id;bytes=4;mime='text/plain';hash=$null;checksum='bad'}
$manifest=@{format=1;dump=(Get-FileHash $dump).Hash;inventory=@{files=@($entry)}}
function docker { throw 'Preflight unexpectedly invoked Docker' }
. "$PSScriptRoot/../scripts/backup-path.ps1"
$brackets=[IO.Directory]::CreateDirectory("$root/private[1]")
if ((Resolve-DocMindBackupDestination $brackets.FullName) -ne $brackets.FullName) { throw 'Changed literal path' }
$repo=[IO.Directory]::CreateDirectory("$root/repo")
[IO.Directory]::CreateDirectory("$repo/.git") | Out-Null
[IO.Directory]::CreateDirectory("$repo/subdir") | Out-Null
$linkType=if ($IsWindows) { 'Junction' } else { 'SymbolicLink' }
$link=New-Item -ItemType $linkType -Path "$root/alias" -Target $repo.FullName
foreach ($path in "$PSScriptRoot/..","$repo/subdir","$link/subdir") {
    try {
        & $scriptPath -Destination $path
        throw 'Accepted a repository destination'
    } catch {
        if ($_.Exception.Message -notlike '*outside the repository*') { throw }
    }
}
Write-Output 'PASS literal destination and repository exclusions'
function Assert-Rejected([string]$message,[string]$project='dmrestoretest01') {
    $manifest | ConvertTo-Json -Depth 6 | Set-Content "$root/manifest.json"
    try {
        & $scriptPath -RestoreToNewProject $project -From $root
    } catch {
        if ($_.Exception.Message -notlike "*$message*") { throw }
        Write-Output "PASS $message"
        return
    }
    throw "Accepted invalid backup: $message"
}
Assert-Rejected 'Choose dmrestore' 'docmind'
Assert-Rejected 'Damaged file backup'
$entry.hash='bad'
Assert-Rejected 'Document checksum mismatch'
$entry.hash=$null
$entry.bytes=9
Assert-Rejected 'size or type mismatch'
$entry.bytes=4
$entry.id='../other'
Assert-Rejected 'Unexpected file name'
$entry.id=$id
[IO.File]::WriteAllText("$root/files/orphan",'extra')
Assert-Rejected 'Unexpected or missing'
[IO.File]::WriteAllText($dump,'corrupt')
Assert-Rejected 'format or checksum mismatch'
