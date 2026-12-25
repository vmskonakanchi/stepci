# stepci installer for Windows (PowerShell 5.1 or later).
#
#   irm https://raw.githubusercontent.com/vmskonakanchi/stepci/main/install.ps1 | iex
#
# Environment variables:
#   STEPCI_VERSION         Release tag to install, e.g. v0.2.0 (default: latest stable release).
#   STEPCI_INSTALL_DIR     Directory to install into (default: %LOCALAPPDATA%\stepci\bin).
#   STEPCI_NO_MODIFY_PATH  Set to 1 to leave your PATH unchanged.
#
# The download is verified against the release's checksums.txt before anything is installed.
# Linux, macOS, and WSL users should use install.sh instead.

function Install-Stepci {
    $ErrorActionPreference = 'Stop'
    $ProgressPreference = 'SilentlyContinue' # the progress bar makes Invoke-WebRequest very slow on 5.1

    $repo = 'vmskonakanchi/stepci'
    $onWindows = ($PSVersionTable.PSEdition -eq 'Desktop') -or ($PSVersionTable.Platform -eq 'Win32NT')

    # Windows PowerShell 5.1 may default to TLS 1.0, which GitHub rejects.
    try {
        [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12
    } catch { }

    # Only an amd64 build is published. Windows on ARM runs it under emulation.
    $arch = $env:PROCESSOR_ARCHITECTURE
    if ($onWindows -and $arch -eq 'ARM64') {
        Write-Warning 'stepci install: no native ARM64 build is published; installing the amd64 build, which runs under emulation.'
    } elseif ($onWindows -and $arch -eq 'x86') {
        throw 'stepci install: 32-bit Windows is not supported.'
    }

    $version = if ($env:STEPCI_VERSION) { $env:STEPCI_VERSION } else { 'latest' }
    $installDir = $env:STEPCI_INSTALL_DIR
    if (-not $installDir) {
        $root = if ($env:LOCALAPPDATA) { $env:LOCALAPPDATA } else { Join-Path $HOME '.local' }
        $installDir = Join-Path (Join-Path $root 'stepci') 'bin'
    }

    if ($version -eq 'latest') {
        $base = "https://github.com/$repo/releases/latest/download"
    } else {
        $base = "https://github.com/$repo/releases/download/$version"
    }
    $archive = 'stepci_windows_amd64.zip'

    $tmp = Join-Path ([IO.Path]::GetTempPath()) ("stepci-install-" + [Guid]::NewGuid().ToString('N'))
    New-Item -ItemType Directory -Path $tmp | Out-Null
    try {
        Write-Host "Downloading stepci ($version, windows/amd64)..."
        foreach ($name in @($archive, 'checksums.txt')) {
            try {
                Invoke-WebRequest -UseBasicParsing -Uri "$base/$name" -OutFile (Join-Path $tmp $name)
            } catch {
                throw "stepci install: download failed: $base/$name ($($_.Exception.Message))"
            }
        }

        $expected = $null
        foreach ($line in Get-Content (Join-Path $tmp 'checksums.txt')) {
            if ($line -match '^([0-9a-fA-F]{64})\s+\*?(\S+)\s*$' -and $Matches[2] -eq $archive) {
                $expected = $Matches[1]
            }
        }
        if (-not $expected) { throw "stepci install: $archive not found in checksums.txt" }
        $actual = (Get-FileHash -Algorithm SHA256 -Path (Join-Path $tmp $archive)).Hash
        if ($expected -ne $actual) {
            throw "stepci install: checksum mismatch for $archive (expected $expected, got $actual); nothing was installed"
        }

        $extractDir = Join-Path $tmp 'extract'
        Add-Type -AssemblyName System.IO.Compression.FileSystem
        [IO.Compression.ZipFile]::ExtractToDirectory((Join-Path $tmp $archive), $extractDir)
        $exe = Join-Path $extractDir 'stepci.exe'
        if (-not (Test-Path $exe)) { throw "stepci install: stepci.exe was not found in $archive" }

        New-Item -ItemType Directory -Path $installDir -Force | Out-Null
        $target = Join-Path $installDir 'stepci.exe'
        try {
            Copy-Item -Path $exe -Destination $target -Force
        } catch {
            throw "stepci install: could not write $target. Close any running stepci and try again. ($($_.Exception.Message))"
        }
    } finally {
        Remove-Item -Recurse -Force $tmp -ErrorAction SilentlyContinue
    }

    $installed = Join-Path $installDir 'stepci.exe'
    if ($onWindows) {
        Write-Host "Installed: $installed ($(& $installed --version))"
    } else {
        Write-Host "Installed: $installed"
    }

    # Add the install directory to the user PATH (no admin rights needed).
    $normalized = $installDir.TrimEnd('\', '/')
    if ($env:STEPCI_NO_MODIFY_PATH -eq '1' -or -not $onWindows) {
        Write-Host "PATH not modified. Add $installDir to your PATH to run stepci from anywhere."
    } else {
        $userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
        $entries = @()
        if ($userPath) { $entries = $userPath -split ';' | Where-Object { $_ } }
        $already = $entries | Where-Object { $_.TrimEnd('\', '/') -ieq $normalized }
        if (-not $already) {
            $newPath = (@($entries) + $installDir) -join ';'
            [Environment]::SetEnvironmentVariable('Path', $newPath, 'User')
            Write-Host "Added $installDir to your user PATH. Open a new terminal to use stepci."
        }
        if (-not (($env:Path -split ';') | Where-Object { $_.TrimEnd('\', '/') -ieq $normalized })) {
            $env:Path = "$installDir;$env:Path"
        }
    }

    # stepci talks to the Docker API, so Docker Desktop, Podman, or any DOCKER_HOST engine works.
    if (-not (Get-Command docker -ErrorAction SilentlyContinue) -and
        -not (Get-Command podman -ErrorAction SilentlyContinue) -and
        -not $env:DOCKER_HOST) {
        Write-Warning 'stepci install: no Docker-compatible engine found. Install Docker Desktop or Podman before running stepci.'
    }
}

# Everything runs from this last line, so a truncated download cannot execute a partial script.
Install-Stepci
