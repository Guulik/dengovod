param([switch]$Build, [string]$DatabasePath)
$ErrorActionPreference = 'Stop'
$repo = Split-Path $PSScriptRoot -Parent
$data = Join-Path $repo 'backend/data'
New-Item -ItemType Directory -Force -Path $data | Out-Null
$binary = Join-Path $repo 'backend/bin/server.exe'
if ($Build -or -not (Test-Path $binary)) {
    Push-Location (Join-Path $repo 'backend')
    try { & go build -o $binary ./cmd/server; if ($LASTEXITCODE) { throw 'Backend build failed' } } finally { Pop-Location }
}
if ($Build -or -not (Test-Path (Join-Path $repo 'frontend/dist/index.html'))) {
    Push-Location (Join-Path $repo 'frontend')
    try { & npm.cmd run build; if ($LASTEXITCODE) { throw 'Frontend build failed' } } finally { Pop-Location }
}
foreach ($port in @(8080,4173)) {
    if (Get-NetTCPConnection -LocalPort $port -State Listen -ErrorAction SilentlyContinue) { throw "Port $port is occupied. No existing process was stopped." }
}
$configPath = Join-Path $data 'local-config.json'
if (-not $DatabasePath -and (Test-Path -LiteralPath $configPath)) {
    $DatabasePath = (Get-Content -LiteralPath $configPath -Raw | ConvertFrom-Json).database_path
    if (-not $DatabasePath -or -not (Test-Path -LiteralPath $DatabasePath -PathType Leaf)) { throw 'Configured database is missing; refusing to create an empty replacement' }
}
$db = if ($DatabasePath) { [System.IO.Path]::GetFullPath($DatabasePath) } else { Join-Path $data 'dengovod-demo.db' }
if (Test-Path $db) {
    if ((Test-Path "$db-wal") -or (Test-Path "$db-shm")) { throw 'Database sidecars exist. Make a consistent SQLite backup before starting.' }
    $backup = Join-Path $data ('dengovod.before-local-' + (Get-Date -Format 'yyyyMMdd-HHmmss') + '.db')
    Copy-Item -LiteralPath $db -Destination $backup
    if ((Get-FileHash $db).Hash -ne (Get-FileHash $backup).Hash) { throw 'Backup verification failed' }
}
$env:DATABASE_PATH = $db
$env:HTTP_ADDR = '127.0.0.1:8080'
$backend = Start-Process -FilePath $binary -WorkingDirectory (Join-Path $repo 'backend') -WindowStyle Hidden -PassThru -RedirectStandardOutput (Join-Path $data 'local-backend.log') -RedirectStandardError (Join-Path $data 'local-backend-error.log')
try {
    $ready = $false
    for ($attempt=0; $attempt -lt 30; $attempt++) {
        if ($backend.HasExited) { throw 'Backend exited; see backend/data/local-backend-error.log' }
        if (Get-NetTCPConnection -LocalPort 8080 -State Listen -ErrorAction SilentlyContinue) { $ready=$true; break }
        Start-Sleep -Milliseconds 300
    }
    if (-not $ready) { throw 'Backend did not start' }
    $node = (Get-Command node -ErrorAction Stop).Source
    $web = Start-Process -FilePath $node -ArgumentList 'scripts/serve-production.mjs' -WorkingDirectory (Join-Path $repo 'frontend') -WindowStyle Hidden -PassThru -RedirectStandardOutput (Join-Path $data 'local-web.log') -RedirectStandardError (Join-Path $data 'local-web-error.log')
    $ready = $false
    for ($attempt=0; $attempt -lt 30; $attempt++) {
        if ($web.HasExited) { throw 'Web server exited; see backend/data/local-web-error.log' }
        try { $null = Invoke-WebRequest 'http://127.0.0.1:4173/__health' -UseBasicParsing; $ready=$true; break } catch { Start-Sleep -Milliseconds 300 }
    }
    if (-not $ready) { throw 'Web server did not start' }
    @{ backend=$backend.Id; web=$web.Id; started=(Get-Date).ToString('o') } | ConvertTo-Json | Set-Content (Join-Path $data 'local-processes.json')
    Write-Host 'Ready: http://127.0.0.1:4173 . Logs: backend/data/local-*.log'
} catch {
    if ($web -and -not $web.HasExited) { Stop-Process -Id $web.Id }
    if (-not $backend.HasExited) { Stop-Process -Id $backend.Id }
    throw
}
