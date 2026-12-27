param([switch]$Stop)
$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
$compose = @('compose', '-p', 'docmind-local', '--env-file', (Join-Path $root '.env.example'),
             '-f', (Join-Path $root 'deploy/docker-compose.yml'), '-f', (Join-Path $root 'deploy/compose.local.yml'))
if ($Stop) {
    & docker @compose down
    exit $LASTEXITCODE
}

& docker @compose config --quiet
if ($LASTEXITCODE) { throw 'Проверьте версию Docker Compose и конфигурацию local.' }
$volume = if ($env:OLLAMA_VOLUME) { $env:OLLAMA_VOLUME } else { 'docmind_ollama_models' }
& docker volume create $volume | Out-Null
if ($LASTEXITCODE) { throw 'Не удалось подготовить том моделей.' }
& docker @compose up -d --build
if ($LASTEXITCODE) { throw 'Ошибка запуска. Проверьте логи docker compose -p docmind-local logs.' }
$port = if ($env:LOCAL_API_PORT) { $env:LOCAL_API_PORT } else { '18082' }
$url = "http://127.0.0.1:$port"
foreach ($i in 1..30) {
    try {
        $ready = Invoke-WebRequest "$url/readyz" -TimeoutSec 2 -NoProxy -SkipHttpErrorCheck
        if ($env:DOCMIND_ACCOUNTS) {
            # Authentication runs before readiness. Only the DocMind challenge is expected.
            if ($ready.StatusCode -eq 401 -and $ready.Headers['WWW-Authenticate'] -contains 'Basic realm="DocMind", charset="UTF-8"') {
                Write-Output "DocMind local — $url (требуется вход)"
                exit 0
            }
        } elseif ($ready.StatusCode -eq 200) {
            Write-Output "DocMind local — $url"
            exit 0
        }
    } catch [System.Net.Http.HttpRequestException], [System.OperationCanceledException] {
        # The API may still be starting.
    }
    Start-Sleep -Seconds 1
}
throw 'DocMind не ответил на проверку готовности.'
