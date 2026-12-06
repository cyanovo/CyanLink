# 打包 Windows 客户端压缩包 + 构建 Linux 服务端二进制
$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
$out = Join-Path $root 'out'
$dist = Join-Path $root 'dist'
$go = (Get-Command go.exe -CommandType Application -ErrorAction Stop).Source
$csc = Join-Path $env:WINDIR 'Microsoft.NET\Framework64\v4.0.30319\csc.exe'
$Version = '1.2.6'

New-Item -ItemType Directory -Force $out, $dist | Out-Null

Write-Host '[1/4] 构建 Linux 服务端' -ForegroundColor Cyan
$env:CGO_ENABLED = '0'; $env:GOOS = 'linux'; $env:GOARCH = 'amd64'
Push-Location $root
& $go build -trimpath -ldflags "-s -w -X main.Version=$Version" -o (Join-Path $dist 'server\cyanlink-server') ./cmd/server
if ($LASTEXITCODE -ne 0) { Pop-Location; throw 'server build failed' }
Pop-Location
Remove-Item Env:CGO_ENABLED, Env:GOOS, Env:GOARCH -ErrorAction SilentlyContinue

Write-Host '[2/4] 构建 Windows 客户端核心' -ForegroundColor Cyan
$env:CGO_ENABLED = '0'; $env:GOOS = 'windows'; $env:GOARCH = 'amd64'
Push-Location $root
& $go build -trimpath -ldflags "-s -w -X main.Version=$Version" -o (Join-Path $out 'bin\cyanlink-core.exe') ./cmd/core
if ($LASTEXITCODE -ne 0) { Pop-Location; throw 'core build failed' }
Pop-Location
Remove-Item Env:CGO_ENABLED, Env:GOOS, Env:GOARCH -ErrorAction SilentlyContinue

Write-Host '[3/4] 构建启动器' -ForegroundColor Cyan

$outExe = Join-Path $out 'CyanLink.exe'
$manifest = Join-Path $root 'launcher\app.manifest'
$icon = Join-Path $root 'launcher\icon.ico'
$source = Join-Path $root 'launcher\CyanLink.cs'
& $csc /nologo /target:winexe "/out:$outExe" "/win32manifest:$manifest" "/win32icon:$icon" `
  /r:System.Windows.Forms.dll /r:System.Drawing.dll /r:System.Web.Extensions.dll /optimize+ $source (Join-Path $root 'launcher\LineProject.cs') (Join-Path $root 'launcher\HistoryDialog.cs') (Join-Path $root 'launcher\PortCheckDialog.cs') (Join-Path $root 'launcher\SetupForm.cs') (Join-Path $root 'launcher\Appearance.cs') (Join-Path $root 'launcher\UpdateForm.cs') (Join-Path $root 'launcher\ReleaseInfo.cs') "/resource:$icon,CyanLink.icon"
if ($LASTEXITCODE -ne 0 -or -not (Test-Path $outExe)) { throw 'launcher build failed' }

Write-Host '[4/4] 组装 zip' -ForegroundColor Cyan
$stage = Join-Path $out "stage-$Version\CyanLink"
& tar.exe -czf (Join-Path $out 'bin\server.tar.gz') -C (Join-Path $dist 'server') cyanlink-server cyanlink.service prepare-desktop.sh
if ($LASTEXITCODE -ne 0) { throw 'server bundle failed' }
New-Item -ItemType Directory -Force (Join-Path $stage 'bin') | Out-Null
$uninstaller = Join-Path $stage 'Uninstall.exe'
& $csc /nologo /target:winexe "/out:$uninstaller" "/win32icon:$icon" /r:System.Windows.Forms.dll /r:Microsoft.CSharp.dll (Join-Path $root 'launcher\Uninstaller.cs') (Join-Path $root 'launcher\ReleaseInfo.cs')
if ($LASTEXITCODE -ne 0) { throw 'uninstaller build failed' }
Copy-Item (Join-Path $out 'CyanLink.exe') $stage
Copy-Item (Join-Path $out 'bin\cyanlink-core.exe'), (Join-Path $out 'bin\server.tar.gz') (Join-Path $stage 'bin') -Force
Copy-Item (Join-Path $root 'docs\使用说明.txt') $stage
$zip = Join-Path $dist "CyanLink-Windows-$Version.zip"
if (Test-Path $zip) { Remove-Item $zip -Force }
Compress-Archive -Path $stage -DestinationPath $zip -CompressionLevel Optimal

Write-Host ''
$setup = Join-Path $dist "CyanLink-Setup-$Version.exe"
& $csc /nologo /target:winexe "/out:$setup" "/win32icon:$icon" "/resource:$zip,client.zip" /r:System.Windows.Forms.dll /r:System.IO.Compression.dll /r:System.IO.Compression.FileSystem.dll /r:Microsoft.CSharp.dll (Join-Path $root 'launcher\Installer.cs') (Join-Path $root 'launcher\ReleaseInfo.cs')
if ($LASTEXITCODE -ne 0) { throw 'installer build failed' }
$manifestJson = @{version=$Version;sha256=(Get-FileHash $setup -Algorithm SHA256).Hash} | ConvertTo-Json
[IO.File]::WriteAllText((Join-Path $dist 'release.json'),$manifestJson,[Text.UTF8Encoding]::new($false))
Write-Host '=== 产物 ==='  -ForegroundColor Green
Get-ChildItem $dist -Recurse -File | Where-Object { $_.Name -notlike '*.log' } |
  Select-Object @{n='文件';e={$_.FullName.Replace($root + '\','')}}, @{n='大小';e={'{0:N0} KB' -f ($_.Length/1KB)}} |
  Format-Table -AutoSize | Out-String -Width 200
Get-FileHash $zip -Algorithm SHA256 | ForEach-Object { "zip SHA256: $($_.Hash)" }
