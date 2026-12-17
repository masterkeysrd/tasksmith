# TaskSmith installer for Windows (PowerShell 5.1+ / PowerShell 7+).
#
# Usage:
#   irm https://github.com/masterkeysrd/tasksmith/releases/latest/download/install.ps1 | iex
#
# Environment variables / parameters:
#   VERSION=v0.0.6                            Install a specific release tag (default: latest)
#   INSTALL_DIR=%LOCALAPPDATA%\tasksmith\bin  Target directory for tasksmith.exe
#   NO_MODIFY_PATH=1                          Skip adding INSTALL_DIR to User PATH (or pass -NoPath)

param(
    [string]$Version = $(if ($env:VERSION) { $env:VERSION } else { "latest" }),
    [string]$InstallDir = $(if ($env:INSTALL_DIR) { $env:INSTALL_DIR } else { "" }),
    [switch]$NoPath
)

$ErrorActionPreference = "Stop"

try {
    [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12
} catch {
    # PowerShell 7+ negotiates modern TLS automatically.
}

$Repo = "masterkeysrd/tasksmith"
$Binary = "tasksmith"
$ExeName = "$Binary.exe"

if ([string]::IsNullOrWhiteSpace($InstallDir)) {
    if ([string]::IsNullOrWhiteSpace($env:LOCALAPPDATA)) {
        throw "LOCALAPPDATA is not set; pass -InstallDir or set INSTALL_DIR."
    }
    $InstallDir = Join-Path (Join-Path $env:LOCALAPPDATA "tasksmith") "bin"
}

function Get-TargetArch {
    $arch = $null
    try {
        $arch = [System.Runtime.InteropServices.RuntimeInformation]::OSArchitecture.ToString()
    } catch {
        $arch = $env:PROCESSOR_ARCHITECTURE
    }

    switch -Regex ($arch) {
        "^(X64|AMD64|x86_64)$" { return "x86_64" }
        "^(Arm64|ARM64|aarch64)$" { return "arm64" }
        default { throw "Unsupported architecture '$arch' (supported: x86_64, arm64)." }
    }
}

$Arch = Get-TargetArch
$Archive = "${Binary}_Windows_${Arch}.zip"

if ($Version -eq "latest") {
    $BaseUrl = "https://github.com/$Repo/releases/latest/download"
} else {
    $Tag = if ($Version.StartsWith("v")) { $Version } else { "v$Version" }
    $BaseUrl = "https://github.com/$Repo/releases/download/$Tag"
}

$TmpDir = Join-Path ([System.IO.Path]::GetTempPath()) ("tasksmith-install-" + [System.Guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Path $TmpDir -Force | Out-Null

try {
    $ArchivePath = Join-Path $TmpDir $Archive
    $ChecksumsPath = Join-Path $TmpDir "checksums.txt"

    Write-Host "Downloading $Archive ($Version)..."
    Invoke-WebRequest -Uri "$BaseUrl/$Archive" -OutFile $ArchivePath -UseBasicParsing
    Invoke-WebRequest -Uri "$BaseUrl/checksums.txt" -OutFile $ChecksumsPath -UseBasicParsing

    $ExpectedSum = $null
    foreach ($line in Get-Content -Path $ChecksumsPath) {
        if ($line -match '^\s*([0-9a-fA-F]{64})\s+\*?(.+?)\s*$') {
            if ($Matches[2] -eq $Archive) {
                $ExpectedSum = $Matches[1].ToLowerInvariant()
                break
            }
        }
    }

    if (-not $ExpectedSum) {
        throw "Checksum for $Archive not found in checksums.txt."
    }

    $ActualSum = (Get-FileHash -Path $ArchivePath -Algorithm SHA256).Hash.ToLowerInvariant()
    if ($ActualSum -ne $ExpectedSum) {
        throw "SHA-256 checksum mismatch for $Archive`n  expected: $ExpectedSum`n  actual:   $ActualSum"
    }

    $ExtractDir = Join-Path $TmpDir "extracted"
    Expand-Archive -Path $ArchivePath -DestinationPath $ExtractDir -Force

    $ExtractedBin = Join-Path $ExtractDir $ExeName
    if (-not (Test-Path -Path $ExtractedBin)) {
        throw "$ExeName was not found in $Archive."
    }

    New-Item -ItemType Directory -Path $InstallDir -Force | Out-Null
    $DestPath = Join-Path $InstallDir $ExeName
    $BackupPath = "$DestPath.old"

    if (Test-Path -Path $BackupPath) {
        Remove-Item -Path $BackupPath -Force -ErrorAction SilentlyContinue
    }

    if (Test-Path -Path $DestPath) {
        try {
            & $DestPath daemon stop 2>$null | Out-Null
        } catch {
            # Ignore when no daemon is running or an older binary exits non-zero.
        }

        # Windows forbids overwriting a locked executable, but allows renaming it.
        Move-Item -Path $DestPath -Destination $BackupPath -Force
    }

    try {
        Copy-Item -Path $ExtractedBin -Destination $DestPath -Force
    } catch {
        if ((Test-Path -Path $BackupPath) -and -not (Test-Path -Path $DestPath)) {
            Move-Item -Path $BackupPath -Destination $DestPath -Force -ErrorAction SilentlyContinue
        }
        throw
    }

    if (Test-Path -Path $BackupPath) {
        Remove-Item -Path $BackupPath -Force -ErrorAction SilentlyContinue
    }

    Write-Host "Installed $ExeName to $DestPath"

    $NormalizedInstallDir = $InstallDir.Trim().TrimEnd('\')
    if ([string]::IsNullOrEmpty($NormalizedInstallDir)) {
        $NormalizedInstallDir = $InstallDir.Trim()
    }

    $SkipPathUpdate = $NoPath.IsPresent -or ($env:NO_MODIFY_PATH -in @("1", "true", "TRUE", "yes", "YES"))

    $SessionEntries = @()
    if (-not [string]::IsNullOrWhiteSpace($env:Path)) {
        $SessionEntries = @(
            $env:Path.Split(';') |
                ForEach-Object { $_.Trim() } |
                Where-Object { -not [string]::IsNullOrWhiteSpace($_) }
        )
    }

    $InSessionPath = $false
    foreach ($entry in $SessionEntries) {
        if ($entry.TrimEnd('\') -ieq $NormalizedInstallDir) {
            $InSessionPath = $true
            break
        }
    }

    if ($SkipPathUpdate) {
        if (-not $InSessionPath) {
            Write-Host ""
            Write-Host "Note: $InstallDir is not in your PATH. Add it for this session with:"
            Write-Host "  `$env:Path = `"$NormalizedInstallDir;`$env:Path`""
        }
    } else {
        $UserPathRaw = [Environment]::GetEnvironmentVariable("Path", "User")
        $UserEntries = @()
        if (-not [string]::IsNullOrWhiteSpace($UserPathRaw)) {
            $UserEntries = @(
                $UserPathRaw.Split(';') |
                    ForEach-Object { $_.Trim() } |
                    Where-Object { -not [string]::IsNullOrWhiteSpace($_) }
            )
        }

        $InUserPath = $false
        foreach ($entry in $UserEntries) {
            if ($entry.TrimEnd('\') -ieq $NormalizedInstallDir) {
                $InUserPath = $true
                break
            }
        }

        if (-not $InUserPath -and -not $InSessionPath) {
            $NewUserPath = ($UserEntries + $NormalizedInstallDir) -join ';'
            [Environment]::SetEnvironmentVariable("Path", $NewUserPath, "User")
            Write-Host "Added $NormalizedInstallDir to your User PATH."
        }

        if (-not $InSessionPath) {
            $env:Path = ($SessionEntries + $NormalizedInstallDir) -join ';'
        }
    }
} finally {
    if (Test-Path -Path $TmpDir) {
        Remove-Item -Path $TmpDir -Recurse -Force -ErrorAction SilentlyContinue
    }
}
