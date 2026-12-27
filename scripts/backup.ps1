#Requires -Version 7.4
[CmdletBinding(DefaultParameterSetName='Backup')]
param(
    [Parameter(ParameterSetName='Backup',Mandatory)][string]$Destination,
    [Parameter(ParameterSetName='Backup')][ValidatePattern('^[a-z0-9][a-z0-9_-]*$')][string]$Project='docmind',
    [Parameter(ParameterSetName='Restore',Mandatory)][string]$RestoreToNewProject,
    [Parameter(ParameterSetName='Restore',Mandatory)][string]$From
)
$ErrorActionPreference='Stop'
$PSNativeCommandUseErrorActionPreference=$true
$pgImage='pgvector/pgvector:0.8.7-pg17'

function Get-DocMindContainer($role) {
    $ids=@(docker ps -aq --filter "label=com.docker.compose.project=$Project" --filter "label=com.docker.compose.service=$role" --filter "label=com.docker.compose.oneoff=False" --filter "label=com.docker.compose.config-hash")
    if ($ids.Count -ne 1) { throw "Expected one $role in $Project" }
    $item=(docker inspect $ids[0] | ConvertFrom-Json)[0]
    if ($item.State.Status -notin 'exited','running') { throw "Unexpected state for $role" }
    return $item
}

function Get-Inventory($database) {
    $sql=@'
SELECT json_build_object(
 'files',coalesce((SELECT json_agg(json_build_object('id',storage_key,'bytes',size_bytes,'mime',mime_type,'hash',content_hash) ORDER BY storage_key) FROM documents),'[]'),
 'chunks',(SELECT count(*) FROM document_chunks),
 'jobs',(SELECT count(*) FROM ingestion_jobs),
 'checkpoints',(SELECT count(*) FROM embedding_checkpoints),
 'pending_deletions',(SELECT count(*) FROM file_deletions),
 'requires_auth',(SELECT required FROM account_settings),
 'history',(SELECT count(*) FROM question_history),
 'users',(SELECT count(*) FROM managed_accounts),
 'usage',(SELECT count(*) FROM ai_usage_calls),
 'schema',(SELECT json_agg(checksum ORDER BY version) FROM schema_migrations),
 'vector',(SELECT extversion FROM pg_extension WHERE extname='vector'),
 'postgres',current_setting('server_version_num')::int / 10000
);
'@
    $raw=docker exec $database psql -X -U docmind -d docmind -At -v ON_ERROR_STOP=1 -c $sql
    return ($raw | ConvertFrom-Json)
}

function Test-Documents($folder,$inventory) {
    if ((Get-Item -LiteralPath $folder -Force).LinkType) { throw 'Unexpected file directory link' }
    $entries=@(Get-ChildItem -LiteralPath $folder -Force)
    if ($entries.Count -ne $inventory.files.Count) { throw 'Unexpected or missing document files' }
    $seen=[Collections.Generic.HashSet[string]]::new()
    foreach ($item in $inventory.files) {
        if (!$seen.Add($item.id)) { throw 'Duplicate document ID' }
        if ($item.id -cnotmatch '^[a-f0-9-]{36}$') { throw 'Unexpected file name' }
        $file=Get-Item -LiteralPath (Join-Path $folder $item.id) -Force
        if ($file.LinkType -or $file.PSIsContainer -or $file.Length -ne $item.bytes) { throw 'Document size or type mismatch' }
        $hash=[Security.Cryptography.IncrementalHash]::CreateHash([Security.Cryptography.HashAlgorithmName]::SHA256)
        try {
            $hash.AppendData([Text.Encoding]::UTF8.GetBytes($item.mime + [char]0))
            $hash.AppendData([IO.File]::ReadAllBytes($file.FullName))
            $digest=[Convert]::ToHexString($hash.GetHashAndReset())
            if ($item.hash -and $digest -ne $item.hash) { throw 'Document checksum mismatch' }
            $item | Add-Member -NotePropertyName checksum -NotePropertyValue $digest
        } finally { $hash.Dispose() }
    }
}

if ($PSCmdlet.ParameterSetName -eq 'Restore') {
    # Never target an existing volume, database or project.
    if ($RestoreToNewProject -cnotmatch '^dmrestore[a-z0-9]{6,32}$') { throw 'Choose dmrestore followed by 6-32 lowercase letters or digits' }
    $name=$RestoreToNewProject
    $src=(Resolve-Path -LiteralPath $From).Path
    if ($src.TrimEnd([char[]]"/\\").EndsWith('.partial')) { throw 'Incomplete backup' }
    $manifest=Get-Content -LiteralPath "$src/manifest.json" -Raw | ConvertFrom-Json
    if ($manifest.format -ne 1 -or (Get-FileHash -LiteralPath "$src/db.dump").Hash -ne $manifest.dump) { throw 'Backup format or checksum mismatch' }
    if (!$manifest.inventory -or $null -eq $manifest.inventory.files) { throw 'Missing inventory' }
    $expected=$manifest.inventory | ConvertTo-Json -Depth 8 -Compress
    $before=$expected | ConvertFrom-Json
    foreach ($file in $before.files) { $file.PSObject.Properties.Remove('checksum') }
    Test-Documents "$src/files" $before
    if (($before | ConvertTo-Json -Depth 8 -Compress) -cne $expected) { throw 'Damaged file backup' }
    $pg="${name}_postgres_data"
    $files="${name}_document_files"
    if ((docker volume ls -q) -contains $pg -or (docker volume ls -q) -contains $files -or
        (docker ps -aq --filter "label=com.docker.compose.project=$name")) { throw 'Target already exists' }
    $token=[guid]::NewGuid().ToString('N')
    foreach ($vol in $pg,$files) {
        docker volume create --label "docmind.restore=$token" $vol | Out-Null
        if ((docker volume inspect --format '{{index .Labels "docmind.restore"}}' $vol) -ne $token) { throw 'Target ownership mismatch' }
    }
    $savedPassword=$env:POSTGRES_PASSWORD
    try {
        $env:POSTGRES_PASSWORD=[Convert]::ToHexString([Security.Cryptography.RandomNumberGenerator]::GetBytes(32))
        $id=docker run -d --rm --restart=no --network none -e POSTGRES_USER=docmind -e POSTGRES_DB=docmind -e POSTGRES_PASSWORD -v "${pg}:/var/lib/postgresql/data" -v "${files}:/restore" $pgImage
    } finally { $env:POSTGRES_PASSWORD=$savedPassword }
    try {
        docker exec $id sh -ec 'for i in $(seq 1 60); do if pg_isready -h 127.0.0.1 -U docmind -d docmind -q; then exit 0; fi; sleep 1; done; exit 1'
        docker cp "$src/db.dump" "${id}:/tmp/db.dump"
        docker exec $id pg_restore --exit-on-error --single-transaction -U docmind -d docmind /tmp/db.dump
        docker cp "$src/files/." "${id}:/restore/"
        docker exec $id sh -ec 'chown -R 65532:65532 /restore; chmod 700 /restore; find /restore -type f -exec chmod 600 {} +'
        $check=Get-Inventory $id
        if ($check.files.Count -ne $manifest.inventory.files.Count) { throw 'Restored document count mismatch' }
        $checksums=@{}
        foreach ($file in $before.files) { $checksums[$file.id]=$file.checksum }
        foreach ($file in $check.files) {
            if ($file.id -cnotmatch '^[a-f0-9-]{36}$') { throw 'Invalid restored document ID' }
            $sum=docker exec --user 65532:65532 $id sha256sum "/restore/$($file.id)"
            if ($sum.Split(' ')[0] -ne (Get-FileHash -LiteralPath "$src/files/$($file.id)").Hash) { throw 'Restored file mismatch' }
            $file | Add-Member -NotePropertyName checksum -NotePropertyValue $checksums[$file.id]
        }
        if (($check | ConvertTo-Json -Depth 8 -Compress) -cne $expected) { throw 'Restored inventory mismatch' }
    } finally { docker stop -t 60 $id | Out-Null }
    Write-Output "Verified offline restore: $pg, $files"
    return
}

$base=(Resolve-Path -LiteralPath $Destination).Path
$repo=(Resolve-Path "$PSScriptRoot/..").Path
if ($base -eq $repo -or $base.StartsWith($repo+[IO.Path]::DirectorySeparatorChar,[StringComparison]::OrdinalIgnoreCase)) { throw 'Choose a private destination outside the repository' }
function Save-DocMindBackup {
    $db=Get-DocMindContainer postgres
    $api=Get-DocMindContainer api
    $worker=Get-DocMindContainer worker
    if (!$db.State.Running -or $db.Config.Image -ne $pgImage) { throw 'Expected a running DocMind PostgreSQL 17 container' }
    $volume=($api.Mounts | Where-Object Destination -eq '/data/documents').Name
    if (!$volume -or $volume -ne ($worker.Mounts | Where-Object Destination -eq '/data/documents').Name) { throw 'Unexpected storage layout' }
    $target=Join-Path $base ("$Project-"+[DateTime]::UtcNow.ToString('yyyyMMddTHHmmssZ')+'-'+[guid]::NewGuid().ToString('N'))
    $tmp="$target.partial"
    New-Item -ItemType Directory -Path $tmp | Out-Null
    $running=@(@($api,$worker) | Where-Object {$_.State.Running} | ForEach-Object {$_.Id})
    try {
        if ($running.Count) { docker stop -t 60 @running | Out-Null }
        foreach ($writer in $api,$worker) {
            if ((docker inspect --format '{{.State.Status}}' $writer.Id) -ne 'exited') { throw 'Writers still active' }
        }
        $point=[DateTime]::UtcNow.ToString('o')
        $inventory=Get-Inventory $db.Id
        docker exec $db.Id pg_dump -U docmind -d docmind -Fc > "$tmp/db.dump"
        docker cp "$($api.Id):/data/documents" "$tmp/files"
        foreach ($writer in $api,$worker) {
            if ((docker inspect --format '{{.State.Status}}' $writer.Id) -ne 'exited') { throw 'Writer restarted during backup' }
        }
    } finally {
        if ($running.Count) { docker start @running | Out-Null }
    }
    Test-Documents "$tmp/files" $inventory
    @{format=1; created_utc=$point; project=$Project; api_image=$api.Image; worker_image=$worker.Image; inventory=$inventory; dump=(Get-FileHash "$tmp/db.dump").Hash} |
        ConvertTo-Json -Depth 8 | Set-Content -LiteralPath "$tmp/manifest.json" -Encoding utf8
    [IO.Directory]::Move($tmp,$target)
    Write-Output $target
}

# Serialize manual and scheduled copies of this project in the same login session.
$lock=[Threading.Mutex]::new($false,"DocMind-backup-$Project")
try {
    try { $acquired=$lock.WaitOne(0) } catch [Threading.AbandonedMutexException] { $acquired=$true }
    if (!$acquired) { throw 'Another backup is running' }
    Save-DocMindBackup
} finally {
    if ($acquired) { $lock.ReleaseMutex() }
    $lock.Dispose()
}
