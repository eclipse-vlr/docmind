# Exercise the launcher without touching Docker or downloading weights.
$ErrorActionPreference = 'Stop'
function docker { $global:LASTEXITCODE = 0 }
function Start-Sleep {}
function Invoke-WebRequest {
    if ($code -ge 400 -and $args -notcontains '-SkipHttpErrorCheck') { throw 'HTTP error' }
    return @{ StatusCode = $code; Headers = @{ 'WWW-Authenticate' = @($challenge) } }
}
function Test-Launcher($code, $accounts, $challenge, $expected) {
    $env:DOCMIND_ACCOUNTS = $accounts
    try {
        $output = & "$PSScriptRoot/../scripts/local.ps1"
    } catch {
        if ($expected -or $_.Exception.Message -notlike 'DocMind не ответил*') { throw }
        return
    }
    if (!$expected -or "$output" -notlike '*http://127.0.0.1:*') { throw "Unexpected launcher result for HTTP $code" }
}
$original = $env:DOCMIND_ACCOUNTS
try {
    $basic = 'Basic realm="DocMind", charset="UTF-8"'
    Test-Launcher 200 '' '' $true
    Test-Launcher 401 'owner:test' $basic $true
    Test-Launcher 401 '' $basic $false
    Test-Launcher 401 'owner:test' 'Basic realm="other"' $false
    Test-Launcher 503 'owner:test' '' $false
    Test-Launcher 200 'owner:test' '' $false
    Write-Output 'Local launcher checks passed'
} finally {
    $env:DOCMIND_ACCOUNTS = $original
}
