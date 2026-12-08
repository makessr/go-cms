#Requires -Version 5.1
<#
.SYNOPSIS
  构建可发布的 GoCMS 目录与压缩包。

.DESCRIPTION
  交叉编译指定平台，并把运行期必需的文件（templates / static / assets / themes）
  一起拷进 dist/<target>/，直接拷到服务器就能跑。

.EXAMPLE
  ./scripts/build.ps1
  ./scripts/build.ps1 -Targets windows/amd64,linux/amd64 -Version 1.2.0
  ./scripts/build.ps1 -NoArchive
#>
[CmdletBinding()]
param(
    [string[]]$Targets = @('windows/amd64', 'linux/amd64', 'linux/arm64'),
    [string]$Version = '',
    [string]$OutDir = 'dist',
    [switch]$NoArchive
)

$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
# 兼容 -Targets "linux/amd64,windows/amd64" 这种写法（-File 传参时数组会被拼成一个字符串）。
$Targets = @($Targets | ForEach-Object { $_ -split ',' } | Where-Object { $_ -and $_.Trim() -ne '' } | ForEach-Object { $_.Trim() })
Push-Location $root
try {
    # 版本号优先用参数，其次读仓库根目录的 VERSION 文件。
    if (-not $Version) {
        if (Test-Path 'VERSION') { $Version = (Get-Content 'VERSION' -TotalCount 1).Trim() }
        if (-not $Version) { $Version = 'dev' }
    }
    if ($Version -notmatch '^[0-9A-Za-z._+-]+$') { throw "版本号只能包含字母、数字和 . _ + -，收到: $Version" }
    $buildTime = (Get-Date).ToUniversalTime().ToString('yyyy-MM-ddTHH:mm:ssZ')

    $runtimeDirs = @('templates', 'static', 'assets', 'themes')
    foreach ($dir in $runtimeDirs) {
        if (-not (Test-Path $dir)) { throw "缺少运行期目录: $dir" }
    }

    if (Test-Path $OutDir) { Remove-Item $OutDir -Recurse -Force }
    New-Item -ItemType Directory -Path $OutDir | Out-Null

    $ldflags = "-s -w -X gocms/internal/cms.Version=$Version -X gocms/internal/cms.BuildTime=$buildTime"
    $archives = @()
    foreach ($target in $Targets) {
        $parts = $target.Split('/')
        if ($parts.Count -ne 2) { throw "目标格式应为 os/arch，例如 linux/amd64，收到: $target" }
        $goos, $goarch = $parts[0], $parts[1]

        $name = "gocms-$goos-$goarch"
        $dest = Join-Path $OutDir $name
        New-Item -ItemType Directory -Path $dest | Out-Null

        $exe = 'gocms'
        if ($goos -eq 'windows') { $exe = 'gocms.exe' }

        Write-Host "构建 $goos/$goarch ..."
        $env:CGO_ENABLED = '0'
        $env:GOOS = $goos
        $env:GOARCH = $goarch
        $buildArgs = @('build', '-trimpath', '-ldflags', $ldflags, '-o', (Join-Path $dest $exe), '.')
        & go @buildArgs
        if ($LASTEXITCODE -ne 0) { throw "go build 失败: $goos/$goarch" }

        foreach ($dir in $runtimeDirs) {
            Copy-Item -Path $dir -Destination (Join-Path $dest $dir) -Recurse -Force
        }
        Copy-Item -Path 'README.md' -Destination $dest -Force
        Copy-Item -Path (Join-Path 'docs' 'DEPLOY.md') -Destination $dest -Force
        Set-Content -Path (Join-Path $dest 'VERSION') -Value $Version -Encoding ASCII

        # 运行期数据目录：数据库、上传、备份都落在这里。
        New-Item -ItemType Directory -Path (Join-Path $dest 'data') -Force | Out-Null
        New-Item -ItemType Directory -Path (Join-Path $dest 'data/uploads') -Force | Out-Null
        Set-Content -Path (Join-Path $dest 'data/.keep') -Value '' -Encoding ASCII

        if (-not $NoArchive) {
            if ($goos -eq 'windows') {
                $zip = Join-Path $OutDir "$name.zip"
                Compress-Archive -Path (Join-Path $dest '*') -DestinationPath $zip -CompressionLevel Optimal
                $archives += $zip
            } else {
                $tgz = Join-Path $OutDir "$name.tar.gz"
                tar -czf $tgz -C $dest .
                if ($LASTEXITCODE -ne 0) { throw "打包失败: $tgz" }
                $archives += $tgz
            }
        }
    }

    if ($archives.Count -gt 0) {
        $sums = foreach ($a in $archives) {
            $hash = (Get-FileHash -LiteralPath $a -Algorithm SHA256).Hash.ToLowerInvariant()
            "$hash  $(Split-Path $a -Leaf)"
        }
        Set-Content -Path (Join-Path $OutDir 'SHA256SUMS') -Value $sums -Encoding ASCII
    }

    Remove-Item Env:GOOS, Env:GOARCH, Env:CGO_ENABLED -ErrorAction SilentlyContinue
    Write-Host "完成，版本 $Version，输出目录: $OutDir"
    foreach ($a in $archives) {
        $size = [math]::Round((Get-Item $a).Length / 1MB, 1)
        Write-Host ("  {0}  {1} MB" -f (Split-Path $a -Leaf), $size)
    }
} finally {
    Pop-Location
}
