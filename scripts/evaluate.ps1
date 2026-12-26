param(
    [string]$ReportDir,
    [ValidateSet('all', 'development', 'holdout')][string]$Split = 'all',
    [ValidateSet("vector", "hybrid")][string]$SearchMode = "vector",
    [switch]$KeepResources,
    [switch]$LocalModel,
    [switch]$YandexPilot,
    [switch]$AllowPaidCalls
)
$ErrorActionPreference = 'Stop'
$repo = Split-Path -Parent $PSScriptRoot
if ($LocalModel -and $YandexPilot) { throw "Choose one provider" }
if ($YandexPilot -and -not $AllowPaidCalls) { throw 'Paid pilot requires explicit -AllowPaidCalls authorization' }
if ($AllowPaidCalls -and -not $YandexPilot) { throw '-AllowPaidCalls requires -YandexPilot' }
if ($YandexPilot -and $Split -ne 'all') { throw 'Yandex pilot uses only the five fixed original cases' }
$project = 'docmind-eval-' + [guid]::NewGuid().ToString('N')
if (-not $ReportDir) { $ReportDir = Join-Path $repo "artifacts/rag-eval/$project" }
$ReportDir = [IO.Path]::GetFullPath($ReportDir)
if (Test-Path -LiteralPath $ReportDir) { throw 'Report directory already exists; choose a new path' }
$containerOS = & docker info --format '{{.OSType}}'
if ($LASTEXITCODE -ne 0 -or $containerOS -ne 'linux') { throw 'Docker Linux engine is unavailable' }
# Refuse any preexisting ownership label, even though the name is random.
foreach ($resource in @('container', 'volume', 'network')) {
    $argsList = @($resource, 'ls', '--filter', "label=com.docker.compose.project=$project", '--quiet')
    if ($resource -eq 'container') { $argsList += '--all' }
    $existing = & docker @argsList
    if ($LASTEXITCODE -ne 0 -or $existing) { throw "Cannot establish exclusive ownership of $resource resources" }
}
New-Item -ItemType Directory -Path $ReportDir -Force | Out-Null
$names = @('EVAL_SEARCH_MODE','EVAL_RUN_ID', 'EVAL_CODE_SHA', 'EVAL_CODE_DIRTY', 'EVAL_REPORT_DIR', 'EVAL_SPLIT', 'EVAL_YANDEX_API_KEY', 'EVAL_YANDEX_FOLDER_ID')
$saved = @{}
foreach ($name in $names) { $saved[$name] = [Environment]::GetEnvironmentVariable($name, 'Process') }
$env:EVAL_SEARCH_MODE = $SearchMode.ToLowerInvariant()
$env:EVAL_RUN_ID = $project
$env:EVAL_CODE_SHA = (& git -C $repo rev-parse HEAD).Trim()
if ($LASTEXITCODE -ne 0) { throw 'Cannot identify code version' }
$env:EVAL_CODE_DIRTY = [string][bool](& git -C $repo status --porcelain)
$env:EVAL_REPORT_DIR = $ReportDir
$env:EVAL_SPLIT = $Split
$compose = @('compose', '--project-name', $project, '--env-file', (Join-Path $repo '.env.example'), '-f', (Join-Path $repo 'deploy/compose.evaluate.yml'))
$code = 1
$cleanupOK = $false
$ledgerRequired = $false
$keepVolume = [bool]$KeepResources
try {
    if ($YandexPilot) {
        # Read only these fields. Never execute .env, print it, or copy it to a report.
        $credentialPath = Join-Path $repo '.env'
        & git -C $repo check-ignore -q -- .env
        if ($LASTEXITCODE -ne 0 -or (& git -C $repo ls-files -- .env)) { throw 'Local credential file must be ignored and untracked' }
        $credentials = @{}
        foreach ($line in [IO.File]::ReadAllLines($credentialPath)) {
            if ($line -match '^\s*(YANDEX_API_KEY|YANDEX_FOLDER_ID)\s*=\s*(.*?)\s*$') {
                $field = $Matches[1]
                $value = $Matches[2]
                if ($value.Length -ge 2 -and (($value.StartsWith('"') -and $value.EndsWith('"')) -or ($value.StartsWith("'") -and $value.EndsWith("'")))) { $value = $value.Substring(1, $value.Length - 2) }
                $credentials[$field] = $value
            }
        }
        if (-not $credentials['YANDEX_API_KEY'] -or -not $credentials['YANDEX_FOLDER_ID']) { throw 'Local Yandex credentials are missing' }
        $env:EVAL_YANDEX_API_KEY = $credentials['YANDEX_API_KEY']
        $env:EVAL_YANDEX_FOLDER_ID = $credentials['YANDEX_FOLDER_ID']
        $compose += @('-f', (Join-Path $repo 'deploy/compose.evaluate.yandex.yml'))
    }
    if ($LocalModel) { $compose += @('-f', (Join-Path $repo 'deploy/compose.evaluate.local.yml')) }
    & docker @compose config --quiet
    if ($LASTEXITCODE -ne 0) { throw 'Invalid evaluation configuration' }
    & docker @compose build 2>&1 | Tee-Object -FilePath (Join-Path $ReportDir 'build.log')
    if ($LASTEXITCODE -ne 0) { throw 'Evaluation image build failed' }
    if ($YandexPilot) {
        # No model requests, no keys and no live ingestion in the oracle tests.
        & docker run --rm --network none --entrypoint python "docmind-evaluation-tools:$project" -m unittest discover -s /eval/source/tests/evaluation -v 2>&1 |
            Tee-Object -FilePath (Join-Path $ReportDir 'oracle-tests.log')
    } else {
        & docker @compose run --rm --entrypoint python evaluate -m unittest discover -s /eval/source/tests/evaluation -v 2>&1 |
            Tee-Object -FilePath (Join-Path $ReportDir 'oracle-tests.log')
    }
    if ($LASTEXITCODE -ne 0) { throw 'Evaluation oracle or failure-cleanup tests failed' }
    & docker @compose up -d --no-build api worker
    if ($LASTEXITCODE) { throw 'Service startup failed' }
    & docker @compose up --no-start --no-deps --no-build evaluate
    if ($LASTEXITCODE) { throw 'Evaluator creation failed' }
    if ($LocalModel) {
        & docker @compose exec -T ollama ollama list | Set-Content (Join-Path $ReportDir 'models.txt')
        if ($LASTEXITCODE) { throw 'Cannot identify local models' }
    }
    $images = @{}
    foreach ($service in 'postgres','migrate','api','worker','evaluate') {
        $container = & docker @compose ps -aq $service
        if ($LASTEXITCODE -or @($container).Count -ne 1) { throw "Missing or ambiguous container for $service" }
        $image = & docker inspect --format '{{.Image}}' $container
        if ($LASTEXITCODE -or $image -cnotmatch '^sha256:[a-f0-9]{64}$') { throw "Invalid image for $service" }
        $images[$service] = $image
    }
    $images | ConvertTo-Json | Set-Content -LiteralPath (Join-Path $ReportDir 'images.json') -Encoding utf8
    $ledgerRequired = [bool]$YandexPilot
    & docker start -a $container 2>&1 | Tee-Object -FilePath (Join-Path $ReportDir 'run.log')
    $code = $LASTEXITCODE
    if ($code -eq 0) {
        $state = & docker inspect --format '{{.State.Status}}/{{.State.ExitCode}}' $container
        if ($LASTEXITCODE -or $state -ne 'exited/0') { throw 'Evaluator did not exit successfully' }
    }

}
catch {
    $code = 1
    $_.Exception.Message | Set-Content -LiteralPath (Join-Path $ReportDir 'runner-error.txt') -Encoding utf8
    Write-Warning $_.Exception.Message
}
finally {
    if ($ledgerRequired) {
        try {
            & docker @compose stop evaluate worker api 2>&1 | Out-Null
            if ($LASTEXITCODE) { throw "Cannot freeze ledger" }
            # Export numbers and safe status metadata only; model URIs contain a folder ID.
            $sql = "SELECT COALESCE(json_agg(t ORDER BY id),'[]'::json)::text FROM (SELECT id,day,kind,status,input_tokens,output_tokens,estimated_nanorub,reserved_nanorub,input_rate,output_rate,http_status,duration_ms,prompt_version FROM ai_usage_calls) t"
            & docker @compose exec -T postgres psql -U docmind -d docmind_eval -At -c $sql |
                Set-Content -LiteralPath (Join-Path $ReportDir 'ledger.json') -Encoding utf8
            if ($LASTEXITCODE -ne 0) { throw 'Pilot ledger export failed' }
        } catch {
            $code = 1
            $keepVolume = $true
            Write-Warning "Ledger unavailable. Database volume preserved for $project"
        }
    }
    & docker @compose logs --no-color 2>&1 | Set-Content -LiteralPath (Join-Path $ReportDir 'services.log') -Encoding utf8
    $down = @('down', '--remove-orphans')
    if (-not $keepVolume) { $down += '--volumes' }
    & docker @compose @down 2>&1 | Set-Content -LiteralPath (Join-Path $ReportDir 'teardown.log') -Encoding utf8
    $downCode = $LASTEXITCODE
    if (-not $KeepResources) {
        foreach ($role in 'api','tools','worker') {
            $tag = "docmind-evaluation-${role}:$project"
            & docker image rm $tag 2>&1 | Out-Null
            if ($LASTEXITCODE -and $code -eq 0) { $downCode = 1 }
        }
    }
    $containers = @(& docker container ls --all --filter "label=com.docker.compose.project=$project" --quiet)
    $containerCode = $LASTEXITCODE
    $volumes = @(& docker volume ls --filter "label=com.docker.compose.project=$project" --quiet)
    $volumeCode = $LASTEXITCODE
    $networks = @(& docker network ls --filter "label=com.docker.compose.project=$project" --quiet)
    $networkCode = $LASTEXITCODE
    $cleanupOK = $downCode -eq 0 -and $containerCode -eq 0 -and $volumeCode -eq 0 -and $networkCode -eq 0 -and $containers.Count -eq 0 -and ($KeepResources -or $volumes.Count -eq 0) -and $networks.Count -eq 0
    @{project=$project; exit_code=$code; keep_resources=[bool]$KeepResources; resource_cleanup=$cleanupOK; remaining_containers=$containers; remaining_volumes=$volumes; remaining_networks=$networks} |
        ConvertTo-Json -Depth 4 | Set-Content -LiteralPath (Join-Path $ReportDir 'environment.json') -Encoding utf8
    foreach ($name in $names) { [Environment]::SetEnvironmentVariable($name, $saved[$name], 'Process') }
    if (-not (Test-Path -LiteralPath (Join-Path $ReportDir 'REPORT.md'))) {
        "# Ошибка прогона`n`nОценка не завершена. Смотрите runner-error.txt, build.log, run.log и environment.json." |
            Set-Content -LiteralPath (Join-Path $ReportDir 'REPORT.md') -Encoding utf8
    }
}
Write-Output "Report: $ReportDir"
if ($code -ne 0 -or -not $cleanupOK) { exit 1 }
