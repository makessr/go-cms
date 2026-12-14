#Requires -Version 5.1
<#
.SYNOPSIS
  备份恢复演练：把备份包解到临时目录、起临时实例、做 HTTP 健康检查。

.DESCRIPTION
  用于验证「备份真的能恢复」，全程不碰生产数据：

  说明：本脚本只自动演练 SQLite 备份（本地 / 测试 / 旧站兼容场景）；生产 MySQL / PostgreSQL
  的备份恢复请按 docs/DEPLOY.md「备份与升级」用逻辑备份到后台「备份 → 恢复」或 gocms load。

  1. 校验备份文件存在（只支持 GoCMS 明文 zip；.enc 需先在后台解密，
     MySQL / PostgreSQL 的 dump.sql 需要外部数据库，脚本都会明确报错）；
  2. 解包到 <WorkDir>\extract，按 manifest.json 校验 app=driver=sqlite，
     把 cms.db 与 uploads/ 放进 <WorkDir>\data；备份包里的 config.json 不拷贝
     （它记录的是生产环境的数据库路径），改用 CMS_DB_DRIVER / CMS_DB_DSN 指向临时库；
  3. 以二进制所在目录为工作目录启动实例（GoCMS 按当前目录加载 templates/static/themes/assets），
     CMS_DATA_DIR 指向临时数据目录，只监听 127.0.0.1:<Port>；启动前清空从当前会话继承的
     CMS_DB_* / CMS_BACKUP_* / CMS_ALERT_WEBHOOK，避免误连生产库或触发自动备份；
  4. 30 秒内轮询 / 与 /healthz，返回 200 即通过；/sitemap.xml 要求 200，若站点设置里关闭了
     sitemap（seo_sitemap_enabled=false）返回 404 则按「跳过」处理并提示；
  5. 结束时停掉进程：通过后清理临时目录（加 -Keep 保留），失败时保留目录与进程日志供排查。

  任何一步失败都以退出码 1 结束。

  说明：GoCMS 没有 `gocms restore` CLI，恢复入口是后台「备份 → 恢复」。本脚本走等价路径——
  把备份内容还原成一个 data 目录，再用同一个二进制启动，相当于在另一台机器上恢复后抽查。

.PARAMETER BackupFile
  备份 zip 路径（后台「备份」页下载的包，或 CMS_BACKUP_DIR 里的文件）。必填。

.PARAMETER Binary
  gocms 可执行文件，默认当前目录的 .\gocms.exe。它所在目录必须带 templates/ 与 static/。

.PARAMETER WorkDir
  临时目录，默认 .\.tmp\restore-drill。已存在时需加 -Force 才会清空。

.PARAMETER Port
  临时实例监听端口，默认 8199，只绑 127.0.0.1。

.PARAMETER Keep
  演练通过后也保留临时目录（恢复出来的 data、标准输出与错误日志）。

.PARAMETER Force
  临时目录已存在时先清空再演练。

.EXAMPLE
  ./scripts/restore-drill.ps1 -BackupFile .\data\backups\backup-20261214-030000.zip

.EXAMPLE
  ./scripts/restore-drill.ps1 -BackupFile D:\backup\cms.zip -Binary .\dist\gocms-windows-amd64\gocms.exe -Port 8299 -Keep
#>
[CmdletBinding()]
param(
    [Parameter(Mandatory = $true, Position = 0)]
    [string]$BackupFile,
    [string]$Binary = '.\gocms.exe',
    [string]$WorkDir = '.\.tmp\restore-drill',
    [int]$Port = 8199,
    [switch]$Keep,
    [switch]$Force
)

$ErrorActionPreference = 'Stop'

function Write-Step([string]$Text) {
    Write-Host "==> $Text"
}

function Get-FullPath([string]$Path) {
    return $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($Path)
}

function Get-HttpStatus([string]$Url) {
    try {
        $resp = Invoke-WebRequest -Uri $Url -UseBasicParsing -TimeoutSec 3 -MaximumRedirection 0 -ErrorAction Stop
        return [int]$resp.StatusCode
    } catch {
        $r = $_.Exception.Response
        if ($null -ne $r) {
            return [int]$r.StatusCode
        }
        return 0
    }
}

function Read-LogTail([string]$Path, [int]$Lines = 20) {
    if (-not (Test-Path -LiteralPath $Path)) {
        return '(没有日志文件)'
    }
    return ((Get-Content -LiteralPath $Path -Tail $Lines -ErrorAction SilentlyContinue) -join [Environment]::NewLine)
}

$proc = $null
$savedEnv = @{}
$envNames = @(
    'CMS_ADDR', 'CMS_DATA_DIR', 'CMS_BASE_URL', 'CMS_DB_DRIVER', 'CMS_DB_DSN',
    'CMS_BACKUP_INTERVAL', 'CMS_BACKUP_DIR', 'CMS_BACKUP_KEEP', 'CMS_BACKUP_REMOTE_DIR',
    'CMS_BACKUP_PASSPHRASE', 'CMS_BACKUP_S3_ENDPOINT', 'CMS_BACKUP_S3_BUCKET',
    'CMS_BACKUP_S3_REGION', 'CMS_BACKUP_S3_ACCESS_KEY', 'CMS_BACKUP_S3_SECRET_KEY',
    'CMS_BACKUP_S3_PREFIX', 'CMS_BACKUP_S3_PATH_STYLE', 'CMS_ALERT_WEBHOOK', 'CMS_SEED_DEMO'
)
$workFull = $null
$stdoutLog = $null
$stderrLog = $null
$dataDir = $null
$ok = $false
$failReason = ''

try {
    Write-Step '检查备份文件'
    if (-not (Test-Path -LiteralPath $BackupFile -PathType Leaf)) {
        throw "备份文件不存在或不是文件：$BackupFile"
    }
    $backupFull = (Resolve-Path -LiteralPath $BackupFile).ProviderPath
    if ($backupFull -like '*.enc') {
        throw "备份已加密（.enc）：GoCMS 没有 CLI 解密命令。请先在后台「备份」页用同一个 CMS_BACKUP_PASSPHRASE 解密/恢复，或把明文 zip 交给本脚本。"
    }
    $backupSize = [math]::Round((Get-Item -LiteralPath $backupFull).Length / 1MB, 2)

    Write-Step '检查可执行文件'
    if (-not (Test-Path -LiteralPath $Binary -PathType Leaf)) {
        throw "gocms 可执行文件不存在：$Binary（默认 .\gocms.exe，可用 -Binary 指定）"
    }
    $binFull = (Resolve-Path -LiteralPath $Binary).ProviderPath
    $binDir = Split-Path -Parent $binFull
    foreach ($needle in @('templates', 'static')) {
        if (-not (Test-Path -LiteralPath (Join-Path $binDir $needle))) {
            throw "二进制目录缺少 $needle/：GoCMS 按工作目录加载模板与静态资源。请用完整发布目录里的 gocms，或把二进制放到产物根目录。"
        }
    }

    Write-Step '准备临时目录'
    $workFull = Get-FullPath $WorkDir
    $workTrimmed = $workFull.TrimEnd('\', '/')
    if ($workTrimmed -eq '' -or $workTrimmed -match '^[A-Za-z]:$') {
        throw "拒绝把临时目录设为 $workFull"
    }
    if (Test-Path -LiteralPath $workFull) {
        if (-not $Force) {
            throw "临时目录已存在：$workFull。确认可以清空后加 -Force，或换一个 -WorkDir。"
        }
        Remove-Item -LiteralPath $workFull -Recurse -Force
    }
    New-Item -ItemType Directory -Path $workFull -Force | Out-Null
    $dataDir = Join-Path $workFull 'data'
    $extractDir = Join-Path $workFull 'extract'
    New-Item -ItemType Directory -Path $dataDir -Force | Out-Null

    Write-Step "检查端口 $Port 是否可用"
    $tcp = New-Object System.Net.Sockets.TcpClient
    $portInUse = $false
    try {
        $tcp.Connect('127.0.0.1', $Port)
        $portInUse = $true
    } catch {
        $portInUse = $false
    } finally {
        $tcp.Close()
    }
    if ($portInUse) {
        throw "端口 $Port 已被占用，换个 -Port 再试。"
    }

    Write-Step "解包备份（$backupSize MB）"
    Expand-Archive -LiteralPath $backupFull -DestinationPath $extractDir -Force
    if (-not (Test-Path -LiteralPath (Join-Path $extractDir 'manifest.json'))) {
        throw '解包后没有 manifest.json，这不像是 GoCMS 的备份包。'
    }
    $dbSrc = Join-Path $extractDir 'cms.db'
    $dumpSrc = Join-Path $extractDir 'dump.sql'
    $manifestPath = Join-Path $extractDir 'manifest.json'
    $manifest = $null
    try {
        $manifest = Get-Content -LiteralPath $manifestPath -Raw | ConvertFrom-Json
    } catch {
        throw "manifest.json 无法解析：$($_.Exception.Message)"
    }
    if ($manifest.app -and $manifest.app -ne 'gocms') {
        throw "这个压缩包不是 GoCMS 的备份（manifest.app=$($manifest.app)）。"
    }
    $manifestDriver = "$($manifest.driver)"
    if ($manifestDriver -and $manifestDriver -ne 'sqlite') {
        throw "备份来自 $manifestDriver，本脚本只自动演练 SQLite 备份（$manifestDriver 的 dump.sql 需要外部数据库，请到后台「备份 → 恢复」导入）。"
    }
    if (Test-Path -LiteralPath $dbSrc) {
        Copy-Item -LiteralPath $dbSrc -Destination (Join-Path $dataDir 'cms.db') -Force
    } elseif (Test-Path -LiteralPath $dumpSrc) {
        throw '备份是 MySQL / PostgreSQL 逻辑备份（dump.sql），需要外部数据库：先启动同版本 GoCMS 让它建表，再到后台「备份 → 恢复」导入；本脚本只自动演练 SQLite 备份。'
    } else {
        throw '备份包里没有 cms.db 或 dump.sql，备份可能不完整。'
    }
    # config.json 不拷贝：里面是生产环境的 driver/DSN，可能指回生产库；改用下面的环境变量。
    $uploadsSrc = Join-Path $extractDir 'uploads'
    if (Test-Path -LiteralPath $uploadsSrc) {
        Copy-Item -LiteralPath $uploadsSrc -Destination (Join-Path $dataDir 'uploads') -Recurse -Force
    }

    Write-Step "启动临时实例 http://127.0.0.1:$Port/（数据目录 $dataDir）"
    foreach ($name in $envNames) {
        $savedEnv[$name] = [Environment]::GetEnvironmentVariable($name)
        [Environment]::SetEnvironmentVariable($name, $null)
    }
    [Environment]::SetEnvironmentVariable('CMS_ADDR', "127.0.0.1:$Port")
    [Environment]::SetEnvironmentVariable('CMS_DATA_DIR', $dataDir)
    [Environment]::SetEnvironmentVariable('CMS_BASE_URL', "http://127.0.0.1:$Port")
    [Environment]::SetEnvironmentVariable('CMS_BACKUP_INTERVAL', '0')
    [Environment]::SetEnvironmentVariable('CMS_DB_DRIVER', 'sqlite')
    [Environment]::SetEnvironmentVariable('CMS_DB_DSN', (Join-Path $dataDir 'cms.db'))

    $stdoutLog = Join-Path $workFull 'gocms.stdout.log'
    $stderrLog = Join-Path $workFull 'gocms.stderr.log'
    $proc = Start-Process -FilePath $binFull -WorkingDirectory $binDir -PassThru `
        -RedirectStandardOutput $stdoutLog -RedirectStandardError $stderrLog -WindowStyle Hidden

    Write-Step '轮询 / 与 /healthz（超时 30 秒）'
    $baseUrl = "http://127.0.0.1:$Port"
    $deadline = (Get-Date).AddSeconds(30)
    $baseStatus = 0
    $healthStatus = 0
    $sitemapStatus = 0
    while ((Get-Date) -lt $deadline) {
        if ($proc.HasExited) {
            throw "临时实例启动后退出（exit code $($proc.ExitCode)）。stderr 尾部：`n$(Read-LogTail $stderrLog)"
        }
        $baseStatus = Get-HttpStatus "$baseUrl/"
        $healthStatus = Get-HttpStatus "$baseUrl/healthz"
        $sitemapStatus = Get-HttpStatus "$baseUrl/sitemap.xml"
        if ($baseStatus -eq 200 -and $healthStatus -eq 200) {
            break
        }
        Start-Sleep -Milliseconds 500
    }
    if ($proc.HasExited) {
        throw "临时实例启动后退出（exit code $($proc.ExitCode)）。stderr 尾部：`n$(Read-LogTail $stderrLog)"
    }
    if ($baseStatus -ne 200 -or $healthStatus -ne 200) {
        throw "30 秒内首页或健康检查未返回 200（/=$baseStatus，/healthz=$healthStatus）。stderr 尾部：`n$(Read-LogTail $stderrLog)"
    }
    if ($sitemapStatus -eq 200) {
        Write-Host '    / = 200，/healthz = 200，/sitemap.xml = 200'
    } elseif ($sitemapStatus -eq 404) {
        Write-Host '    / = 200，/healthz = 200；/sitemap.xml = 404（站点可能关闭了 sitemap，跳过）' -ForegroundColor Yellow
    } else {
        throw "/sitemap.xml 未返回 200 或 404（状态码 $sitemapStatus），恢复后的站点可能不完整。"
    }

    Write-Host ('    恢复出的 SQLite 库：{0}（{1} KB）' -f (Join-Path $dataDir 'cms.db'), [math]::Round((Get-Item -LiteralPath (Join-Path $dataDir 'cms.db')).Length / 1KB, 1))
    $ok = $true
} catch {
    $failReason = $_.Exception.Message
} finally {
    if ($null -ne $proc) {
        if (-not $proc.HasExited) {
            Stop-Process -Id $proc.Id -Force -ErrorAction SilentlyContinue
        }
        try {
            $null = $proc.WaitForExit(5000)
        } catch {
            # 进程对象已退出或已释放，忽略。
        }
    }
    foreach ($name in $envNames) {
        if ($savedEnv.ContainsKey($name)) {
            [Environment]::SetEnvironmentVariable($name, $savedEnv[$name])
        }
    }
}

if ($ok) {
    if (-not $Keep) {
        Remove-Item -LiteralPath $workFull -Recurse -Force
        Write-Host "备份恢复演练通过：$backupFull（临时目录已清理，加 -Keep 可保留）" -ForegroundColor Green
    } else {
        Write-Host "备份恢复演练通过：$backupFull（临时目录保留在 $workFull）" -ForegroundColor Green
    }
    exit 0
}

Write-Host "备份恢复演练失败：$failReason" -ForegroundColor Red
if ($null -ne $workFull -and (Test-Path -LiteralPath $workFull)) {
    if ($null -ne $stderrLog) {
        Write-Host "临时目录与日志已保留：$workFull"
        Write-Host "  进程 stderr：$stderrLog"
    } else {
        Write-Host "临时目录已保留：$workFull"
    }
}
exit 1
