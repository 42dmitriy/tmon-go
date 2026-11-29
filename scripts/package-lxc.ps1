$ErrorActionPreference = 'Stop'
$projectRoot = [IO.Path]::GetFullPath((Join-Path $PSScriptRoot '..'))
$outputDir = Join-Path $projectRoot '.tools\deployment'
$stagingDir = Join-Path $outputDir 'staging'
$archivePath = Join-Path $outputDir 'tmon-lxc.zip'
New-Item -ItemType Directory -Path $stagingDir -Force | Out-Null

# Explicit allowlist: the real .env, databases, browser profiles and torrents
# must never be picked up by a recursive project archive.
$files = [ordered]@{
    'tmon' = 'bin\tmon'
    'tmon.service' = 'deploy\tmon.service'
    'byparr.service' = 'deploy\byparr.service'
    'tmon.env.example' = '.env.example'
    'byparr.env.example' = 'deploy\byparr.env.example'
    'LXC-DEPLOYMENT.md' = 'docs\LXC-DEPLOYMENT.md'
    'BYPARR-LXC.md' = 'docs\BYPARR-LXC.md'
    'MONITORING.md' = 'docs\MONITORING.md'
    'QBITTORRENT.md' = 'docs\QBITTORRENT.md'
    'SETTINGS.md' = 'docs\SETTINGS.md'
}
$archiveFiles = @()
$checksums = @()
foreach ($name in $files.Keys) {
    $source = Join-Path $projectRoot $files[$name]
    if (-not (Test-Path -LiteralPath $source -PathType Leaf)) {
        throw "Required deployment file not found: $source"
    }
    $destination = Join-Path $stagingDir $name
    Copy-Item -LiteralPath $source -Destination $destination -Force
    $hash = (Get-FileHash -LiteralPath $destination -Algorithm SHA256).Hash.ToLowerInvariant()
    $checksums += "$hash  $name"
    $archiveFiles += $destination
}
$manifestPath = Join-Path $stagingDir 'SHA256SUMS'
[IO.File]::WriteAllText($manifestPath, ($checksums -join "`n") + "`n", [Text.UTF8Encoding]::new($false))
$archiveFiles += $manifestPath
Compress-Archive -LiteralPath $archiveFiles -DestinationPath $archivePath -CompressionLevel Optimal -Force
Get-Item -LiteralPath $archivePath | Select-Object FullName, Length
