#Requires -Version 5.1
<#
.SYNOPSIS
    Windows-host dev orchestration for deploy/dev.bat.

.DESCRIPTION
    Windows counterpart of scripts/dev.sh: every step runs as a Windows host
    process. Only the postgres/redis containers (and the docker CLI that
    manages them) stay in WSL, because the Docker Engine lives there.

      dev.ps1                 start infra, migrate, enable plugins, render host configs
      dev.ps1 --down          stop infra and remove the rendered configs
      dev.ps1 --no-migrate    skip migrate
      dev.ps1 --enable-plugins notice,member   override the plugin list

    STACK_ROOT (Windows path of the raw ../system checkout or the assembled
    staging tree) comes from the environment set by dev.bat; otherwise it
    falls back to WORKSPACE_DIR or ../system.

    Migrations, role setup and plugin enabling talk to the containerized
    postgres through `wsl docker compose exec`, so no bash/python3 is needed
    on either side.
#>
$ErrorActionPreference = 'Stop'

$ScriptsDir = $PSScriptRoot
$DeployDir  = Split-Path -Parent $ScriptsDir
$BuildDir   = Split-Path -Parent $DeployDir
$EnvFile    = Join-Path $DeployDir '.env'
$ComposeFile = Join-Path $DeployDir 'compose\compose.yaml'
$EnabledFile = Join-Path $DeployDir '.dev-enabled-plugins'

function Log($m)  { Write-Host ("==> {0}" -f $m) -ForegroundColor Cyan }
function Ok($m)   { Write-Host ("  ok {0}" -f $m) -ForegroundColor Green }
function Warn($m) { Write-Host ("  !! {0}" -f $m) -ForegroundColor Yellow }
function Die($m)  { Write-Host ("  xx {0}" -f $m) -ForegroundColor Red; exit 1 }
function Note($m) { Write-Host ("     {0}" -f $m) -ForegroundColor DarkGray }

function Show-Usage {
    Write-Host 'usage: dev.ps1 [--down] [--no-migrate] [--enable-plugins a,b]'
    Write-Host '  STACK_ROOT (Windows path) comes from the environment; else WORKSPACE_DIR or ../system.'
}

# ---------------------------------------------------------------------------
# arguments
# ---------------------------------------------------------------------------
$Down = $false
$NoMigrate = $false
$EnablePluginsArg = ''
$idx = 0
while ($idx -lt $args.Count) {
    $arg = $args[$idx]
    if ($arg -eq '--down') { $Down = $true }
    elseif ($arg -eq '--no-migrate') { $NoMigrate = $true }
    elseif ($arg -eq '--enable-plugins') {
        $idx++
        if ($idx -ge $args.Count) { Die '--enable-plugins requires a comma-separated list' }
        $EnablePluginsArg = $args[$idx]
    }
    elseif ($arg -like '--enable-plugins=*') { $EnablePluginsArg = $arg.Substring(17) }
    elseif ($arg -eq '-h' -or $arg -eq '--help') { Show-Usage; exit 0 }
    else { Die ("unknown option: {0}" -f $arg) }
    $idx++
}

# ---------------------------------------------------------------------------
# paths
# ---------------------------------------------------------------------------
function ConvertTo-WslPath([string]$WinPath) {
    # C:\a\b -> /mnt/c/a/b (Docker Desktop-less WSL mounts the same drives).
    if ($WinPath -match '^([A-Za-z]):[\\/](.*)$') {
        $drive = $matches[1].ToLowerInvariant()
        $rest = $matches[2] -replace '\\', '/'
        return ('/mnt/{0}/{1}' -f $drive, ($rest -replace '^/+', ''))
    }
    throw ("not a Windows absolute path: {0}" -f $WinPath)
}

$StackRoot = $env:STACK_ROOT
if (-not $StackRoot -and $env:WORKSPACE_DIR) { $StackRoot = $env:WORKSPACE_DIR }
if (-not $StackRoot) {
    $candidate = Join-Path $BuildDir '..\system\server\go.mod'
    if (Test-Path -LiteralPath $candidate) {
        $StackRoot = (Resolve-Path -LiteralPath (Join-Path $BuildDir '..\system')).Path
    }
    elseif ((Test-Path -LiteralPath (Join-Path $BuildDir 'server')) -and
            (Test-Path -LiteralPath (Join-Path $BuildDir 'admin'))) {
        $StackRoot = $BuildDir
    }
}
if (-not $StackRoot) { Die 'cannot locate the staging root - set STACK_ROOT or WORKSPACE_DIR' }
$StackRoot = (Resolve-Path -LiteralPath $StackRoot).Path
if (-not (Test-Path -LiteralPath (Join-Path $StackRoot 'server'))) {
    Die ("STACK_ROOT={0} has no server/ directory" -f $StackRoot)
}
$DevLocalDir = Join-Path $StackRoot 'server\.dev-local'

$PosixStack  = ConvertTo-WslPath $StackRoot
$PosixDeploy = ConvertTo-WslPath $DeployDir
$PosixEnv    = ConvertTo-WslPath $EnvFile
$PosixCompose = ConvertTo-WslPath $ComposeFile

# ---------------------------------------------------------------------------
# environment (.env + development defaults, mirroring scripts/common.sh)
# ---------------------------------------------------------------------------
function Read-EnvFile([string]$Path) {
    $map = @{}
    if (-not (Test-Path -LiteralPath $Path)) { return $map }
    foreach ($line in [System.IO.File]::ReadAllLines($Path)) {
        $t = $line.Trim()
        if (-not $t -or $t.StartsWith('#')) { continue }
        if ($t -match '^(?:export\s+)?([A-Za-z_][A-Za-z0-9_]*)=(.*)$') {
            $v = $matches[2].Trim()
            if ($v -match '^"(.*)"' -or $v -match "^'(.*)'") { $v = $matches[1] }
            $map[$matches[1]] = $v
        }
    }
    $map
}

if (-not (Test-Path -LiteralPath $EnvFile)) {
    Warn ("no {0} - using the built-in development defaults" -f $EnvFile)
}
$FileEnv = Read-EnvFile $EnvFile

function EnvValue([string]$Name, [string]$Default) {
    if ($FileEnv.ContainsKey($Name)) { return $FileEnv[$Name] }
    return $Default
}

$PgDatabase   = EnvValue 'PG_DATABASE' 'dragz_admin'
$PgUser       = EnvValue 'PG_USER' 'dragz_admin'
$AppUser      = EnvValue 'APP_DB_USER' 'dragz_app'
$AppPw        = EnvValue 'APP_DB_PASSWORD' 'dragz_app'
$MigrateUser  = EnvValue 'MIGRATE_DB_USER' 'dragz_migrate'
$MigratePw    = EnvValue 'MIGRATE_DB_PASSWORD' 'dragz_migrate'
$PlatformUser = EnvValue 'PLATFORM_DB_USER' 'dragz_platform'
$PlatformPw   = EnvValue 'PLATFORM_DB_PASSWORD' 'dragz_platform'
$RedisPassword = EnvValue 'REDIS_PASSWORD' 'dragz_redis_dev'
$DbPort       = EnvValue 'DB_PORT' '5432'
$RedisPort    = EnvValue 'REDIS_PORT' '6379'
$Project      = EnvValue 'COMPOSE_PROJECT_NAME' 'dragz'

# ---------------------------------------------------------------------------
# docker (WSL engine) helpers
# ---------------------------------------------------------------------------
function Invoke-Wsl {
    param([string[]]$WslArgs, [switch]$Capture, [switch]$AllowFail)
    if ($Capture) { return & wsl @WslArgs }
    & wsl @WslArgs
    if (-not $AllowFail -and $LASTEXITCODE -ne 0) {
        throw ("wsl {0} failed (exit {1})" -f ($WslArgs -join ' '), $LASTEXITCODE)
    }
}

function Invoke-Compose {
    param([string[]]$ComposeArgs, [switch]$Capture, [switch]$AllowFail)
    $pre = @('env',
        ('STACK_ROOT={0}' -f $PosixStack),
        ('DEPLOY_DIR={0}' -f $PosixDeploy),
        'docker', 'compose', '-p', $Project)
    if (Test-Path -LiteralPath $EnvFile) { $pre += @('--env-file', $PosixEnv) }
    $pre += @('-f', $PosixCompose)
    $pre += $ComposeArgs
    return Invoke-Wsl -WslArgs $pre -Capture:$Capture -AllowFail:$AllowFail
}

function Get-PostgresCid {
    $cid = Invoke-Compose -ComposeArgs @('ps', '-q', 'postgres') -Capture |
        Select-Object -First 1
    if (-not $cid) { throw 'postgres container not found' }
    return $cid.Trim()
}

function Invoke-PsqlFile {
    # All SQL reaches psql through a copied file (docker cp + psql -f), never
    # as a command-line argument: wsl.exe hands its argv to the default shell,
    # so metacharacters like | ; ( ) in inline SQL would be re-interpreted by
    # bash. The file route also keeps UTF-8 migration bodies intact.
    param([string]$User, [string]$Path, [switch]$Tuples, [switch]$Capture)
    # cp, psql and rm all target the SAME container id: `compose exec postgres`
    # would re-resolve the service, and if the container were recreated between
    # the copy and the exec the file would be "missing" in the new instance.
    # A per-call filename also keeps concurrent/sequential calls from deleting
    # or masking each other's file.
    $cid = Get-PostgresCid
    $inContainer = '/tmp/dragz-dev-{0}.sql' -f [guid]::NewGuid().ToString('N')
    Invoke-Wsl -WslArgs @('docker', 'cp', (ConvertTo-WslPath $Path), ('{0}:{1}' -f $cid, $inContainer))
    try {
        $pre = @('docker', 'exec', $cid, 'psql', '-q')
        if ($Tuples) { $pre += '-tA' }  # unaligned tuples, default fieldsep '|'
        $pre += @('-v', 'ON_ERROR_STOP=1', '-U', $User, '-d', $PgDatabase, '-f', $inContainer)
        $out = Invoke-Wsl -WslArgs $pre -Capture:$Capture
        if ($LASTEXITCODE -ne 0) {
            throw ("psql -f failed as {0} (exit {1})" -f $User, $LASTEXITCODE)
        }
        return $out
    } finally {
        Invoke-Wsl -WslArgs @('docker', 'exec', $cid, 'rm', '-f', $inContainer) -AllowFail | Out-Null
    }
}

function Invoke-PsqlSql {
    param([string]$User, [string]$Sql, [switch]$Tuples, [switch]$Capture)
    $tmp = Join-Path ([System.IO.Path]::GetTempPath()) ('devpsql_{0}.sql' -f [guid]::NewGuid().ToString('N'))
    [System.IO.File]::WriteAllText($tmp, ($Sql.TrimEnd() + ";`n"), (New-Object System.Text.UTF8Encoding($false)))
    try {
        return Invoke-PsqlFile -User $User -Path $tmp -Tuples:$Tuples -Capture:$Capture
    } finally {
        Remove-Item -LiteralPath $tmp -Force -ErrorAction SilentlyContinue
    }
}

function Wait-Postgres([int]$Limit) {
    Write-Host '    waiting for postgres ' -NoNewline
    $waited = 0
    while ($waited -lt $Limit) {
        Invoke-Compose -ComposeArgs @('exec', '-T', 'postgres', 'pg_isready', '-q',
            '-U', $PgUser, '-d', $PgDatabase) -AllowFail
        if ($LASTEXITCODE -eq 0) { Write-Host ' ready'; return }
        Write-Host '.' -NoNewline
        Start-Sleep -Seconds 2
        $waited += 2
    }
    Write-Host ' timeout'
    Die 'postgres did not become ready'
}

function Quote-Sql([string]$v) { return $v.Replace("'", "''") }

# ---------------------------------------------------------------------------
# down
# ---------------------------------------------------------------------------
if ($Down) {
    Log 'stopping dev infra'
    Invoke-Compose -ComposeArgs @('down')
    if (Test-Path -LiteralPath $DevLocalDir) {
        Remove-Item -LiteralPath $DevLocalDir -Recurse -Force
    }
    if (Test-Path -LiteralPath $EnabledFile) { Remove-Item -LiteralPath $EnabledFile -Force }
    Ok 'dev infra stopped (volumes kept)'
    exit 0
}

# ---------------------------------------------------------------------------
# up
# ---------------------------------------------------------------------------
Invoke-Wsl -WslArgs @('docker', 'info') -Capture -AllowFail | Out-Null
if ($LASTEXITCODE -ne 0) { Die 'docker daemon is not running in WSL - start it and retry' }
Invoke-Wsl -WslArgs @('docker', 'compose', 'version') -Capture -AllowFail | Out-Null
if ($LASTEXITCODE -ne 0) { Die 'docker compose plugin not found in WSL' }

Log 'starting postgres and redis (WSL docker)'
Invoke-Compose -ComposeArgs @('up', '-d', 'postgres', 'redis')
Wait-Postgres 90

# --- migrations (Windows port of scripts/migrate.sh) ---
$MigrationsDir = Join-Path $StackRoot 'server\migrations'
$InitSql = Join-Path $DeployDir 'config\postgres\postgres-init.sql'

if (-not $NoMigrate) {
    if (-not (Test-Path -LiteralPath $MigrationsDir)) {
        Die ("no migrations directory at {0}" -f $MigrationsDir)
    }
    if (-not (Test-Path -LiteralPath $InitSql)) { Die ("missing {0}" -f $InitSql) }

    Log 'ensuring RLS roles and grants (postgres-init.sql)'
    Invoke-PsqlFile -User $PgUser -Path $InitSql

    Log 'setting role passwords from deploy/.env'
    Invoke-PsqlSql -User $PgUser -Sql (
        'ALTER ROLE {0} WITH PASSWORD ''{1}''; ALTER ROLE {2} WITH PASSWORD ''{3}''; ALTER ROLE {4} WITH PASSWORD ''{5}''' -f
        $AppUser, (Quote-Sql $AppPw),
        $MigrateUser, (Quote-Sql $MigratePw),
        $PlatformUser, (Quote-Sql $PlatformPw)) | Out-Null

    Log 'ensuring the migration ledger'
    Invoke-PsqlSql -User $MigrateUser -Sql 'CREATE TABLE IF NOT EXISTS schema_migration (version VARCHAR(128) PRIMARY KEY, checksum CHAR(64) NOT NULL, applied_at TIMESTAMPTZ NOT NULL DEFAULT NOW())' | Out-Null

    $ledger = @{}
    $hasLedger = (Invoke-PsqlSql -User $PgUser -Tuples -Capture -Sql "SELECT to_regclass('public.schema_migration') IS NOT NULL") |
        Select-Object -First 1
    if ($hasLedger -and $hasLedger.Trim() -eq 't') {
        foreach ($line in (Invoke-PsqlSql -User $PgUser -Tuples -Capture -Sql 'SELECT version, checksum FROM schema_migration')) {
            $parts = $line.Trim().Split('|')
            if ($parts.Count -ge 2) { $ledger[$parts[0]] = $parts[1] }
        }
    }

    $applied = 0
    $newly = 0
    $files = @(Get-ChildItem -LiteralPath $MigrationsDir -File -Filter '*.sql' | Sort-Object Name)
    if ($files.Count -eq 0) { Die ("no migration files in {0}" -f $MigrationsDir) }
    foreach ($f in $files) {
        $name = $f.Name
        if ($name -notmatch '^([0-9]{3}_[A-Za-z0-9_]+)\.sql$') {
            Die ("invalid migration filename: {0} (expected NNN_snake_name.sql)" -f $name)
        }
        $version = $matches[1]
        $sum = (Get-FileHash -Algorithm SHA256 -LiteralPath $f.FullName).Hash.ToLowerInvariant()
        if ($ledger.ContainsKey($version)) {
            if ($ledger[$version] -ne $sum) {
                Die ("migration {0} was edited after it was applied (applied {1}, current {2}) - restore the file or add a new NNN_ file" -f
                    $version, $ledger[$version].Substring(0, 12), $sum.Substring(0, 12))
            }
            $applied++
            continue
        }
        Log ("applying {0}" -f $version)
        Invoke-PsqlFile -User $MigrateUser -Path $f.FullName
        Invoke-PsqlSql -User $MigrateUser -Sql (
            "INSERT INTO schema_migration (version, checksum) VALUES ('{0}', '{1}')" -f $version, $sum) | Out-Null
        $applied++
        $newly++
    }
    Ok ("migrations up to date ({0} applied, {1} new)" -f $applied, $newly)
}

# --- enable assembled plugins in sys_plugin (before admin-api boots) ---
$EnablePlugins = $EnablePluginsArg
if (-not $EnablePlugins -and (Test-Path -LiteralPath $EnabledFile)) {
    $EnablePlugins = ([System.IO.File]::ReadAllLines($EnabledFile) | Select-Object -First 1)
}
if ($EnablePlugins) {
    $ids = @()
    foreach ($part in ($EnablePlugins -split ',')) {
        $id = ($part -replace '\s', '')
        if (-not $id) { continue }
        if ($id -notmatch '^[a-z][a-z0-9]{2,15}$') { Die ("invalid plugin id: {0}" -f $id) }
        $ids += $id
    }
    if ($ids.Count -gt 0) {
        Log ("enabling plugins in sys_plugin: {0}" -f ($ids -join ', '))
        $sql = ($ids | ForEach-Object {
            "INSERT INTO sys_plugin (plugin_id, name, version, description, is_builtin, enabled) VALUES ('{0}', '{0}', '0.0.0', '', false, true) ON CONFLICT (plugin_id) DO UPDATE SET enabled = true, updated_at = NOW();" -f $_
        }) -join ' '
        Invoke-PsqlSql -User $PgUser -Sql $sql | Out-Null
        Ok ("plugins enabled: {0}" -f ($ids -join ', '))
    }
}

# --- render Windows host configs for air ---
Log ("rendering Windows host configs into {0}" -f $DevLocalDir)
New-Item -ItemType Directory -Force -Path $DevLocalDir | Out-Null
$hostDb = '127.0.0.1:{0}' -f $DbPort
$values = @{
    'DB_DSN'          = 'postgres://{0}:{1}@{2}/{3}?sslmode=disable' -f $AppUser, $AppPw, $hostDb, $PgDatabase
    'DB_MIGRATE_DSN'  = 'postgres://{0}:{1}@{2}/{3}?sslmode=disable' -f $MigrateUser, $MigratePw, $hostDb, $PgDatabase
    'DB_PLATFORM_DSN' = 'postgres://{0}:{1}@{2}/{3}?sslmode=disable' -f $PlatformUser, $PlatformPw, $hostDb, $PgDatabase
    'REDIS_ADDR'      = '127.0.0.1:{0}' -f $RedisPort
    'ALLOW_DEV_SECRETS'      = EnvValue 'ALLOW_DEV_SECRETS' 'true'
    'LOG_LEVEL'              = EnvValue 'LOG_LEVEL' 'info'
    'REDIS_PASSWORD'         = $RedisPassword
    'TZ'                     = EnvValue 'TZ' 'Asia/Shanghai'
    'ADMIN_AUTH_SECRET'      = EnvValue 'ADMIN_AUTH_SECRET' 'development-only-replace-before-production-123456'
    'COOKIE_SECURE'          = EnvValue 'COOKIE_SECURE' 'false'
    'COOKIE_DOMAIN'          = EnvValue 'COOKIE_DOMAIN' ''
    'BOOTSTRAP_ADMIN_USERNAME' = EnvValue 'BOOTSTRAP_ADMIN_USERNAME' 'admin'
    'BOOTSTRAP_ADMIN_PASSWORD' = EnvValue 'BOOTSTRAP_ADMIN_PASSWORD' 'Dragz123'
    'CONFIG_MASTER_KEY'      = EnvValue 'CONFIG_MASTER_KEY' 'MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY='
    'METRICS_ENABLED'        = EnvValue 'METRICS_ENABLED' 'false'
}
foreach ($svc in @('admin-api', 'jobs-runner')) {
    $src = Join-Path $DeployDir ('config\server\{0}.yaml' -f $svc)
    $txt = [System.IO.File]::ReadAllText($src)
    $rendered = [regex]::Replace($txt, '\$\{([A-Za-z_][A-Za-z0-9_]*)\}', {
        param($m)
        $key = $m.Groups[1].Value
        if ($values.ContainsKey($key)) { return $values[$key] }
        return $m.Value
    })
    $dst = Join-Path $DevLocalDir ('{0}.yaml' -f $svc)
    [System.IO.File]::WriteAllText($dst, ($rendered -replace "`r`n", "`n"))
}

Ok 'dev infra is ready'
Note ("stack root -> {0}" -f $StackRoot)
Note ("postgres -> 127.0.0.1:{0}   redis -> 127.0.0.1:{1}" -f $DbPort, $RedisPort)
exit 0
