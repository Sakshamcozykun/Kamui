# Kamui binary installer for Windows (no Go required).
#
# Usage:
#   irm https://raw.githubusercontent.com/Sakshamcozykun/Kamui/main/scripts/install.ps1 | iex
#
# Optional environment variables:
#   KAMUI_INSTALL_DIR  install directory (default: %LOCALAPPDATA%\Programs\Kamui)
#   KAMUI_VERSION      release tag such as v0.4.0 (default: latest)
#   KAMUI_NO_PATH      set to 1 to skip adding the install directory to PATH

$ErrorActionPreference = 'Stop'
[Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12

$repo = 'Sakshamcozykun/Kamui'
$version = if ($env:KAMUI_VERSION) { $env:KAMUI_VERSION.Trim() } else { 'latest' }
if ($version -eq 'latest') {
    $base = "https://github.com/$repo/releases/latest/download"
} else {
    $base = "https://github.com/$repo/releases/download/$version"
}
$asset = 'kamui-windows-amd64.exe'
$installDir = if ($env:KAMUI_INSTALL_DIR) { $env:KAMUI_INSTALL_DIR } else { Join-Path $env:LOCALAPPDATA 'Programs\Kamui' }
$tmp = Join-Path ([IO.Path]::GetTempPath()) ('kamui-install-' + [guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $tmp -Force | Out-Null

try {
    Write-Host 'Downloading Kamui...'
    $download = Join-Path $tmp $asset
    $sumsPath = Join-Path $tmp 'sha256sums.txt'
    Invoke-WebRequest -Uri "$base/$asset" -OutFile $download -UseBasicParsing
    Invoke-WebRequest -Uri "$base/sha256sums.txt" -OutFile $sumsPath -UseBasicParsing

    $line = Get-Content -Path $sumsPath |
        Where-Object { $_ -match "\s\*?$([regex]::Escape($asset))\s*$" } |
        Select-Object -First 1
    if (-not $line) { throw "No checksum found for $asset" }
    $expected = ($line.Trim() -split '\s+')[0].ToLowerInvariant()
    $actual = (Get-FileHash -Path $download -Algorithm SHA256).Hash.ToLowerInvariant()
    if ($actual -ne $expected) { throw "Checksum mismatch for $asset" }

    New-Item -ItemType Directory -Path $installDir -Force | Out-Null
    $dest = Join-Path $installDir 'kamui.exe'
    try {
        Copy-Item -Path $download -Destination $dest -Force
    } catch {
        throw "Could not replace $dest. Close any running kamui window and run the installer again."
    }
    Write-Host "Installed Kamui to $dest"

    if (-not $env:KAMUI_NO_PATH) {
        $userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
        $entries = @()
        if ($userPath) { $entries = @($userPath -split ';' | Where-Object { $_ }) }
        if ($entries -notcontains $installDir) {
            [Environment]::SetEnvironmentVariable('Path', (@($entries) + $installDir) -join ';', 'User')
            Write-Host "Added $installDir to your user PATH."
        }
        if (($env:Path -split ';') -notcontains $installDir) {
            $env:Path = "$installDir;$env:Path"
        }
    }

    Write-Host ''
    Write-Host "Run 'kamui' to start, or 'kamui doctor' to install mpv, yt-dlp, and ffmpeg for playback."
    Write-Host 'If kamui is not found in a new terminal, reopen PowerShell.'
} finally {
    Remove-Item -Path $tmp -Recurse -Force -ErrorAction SilentlyContinue
}
