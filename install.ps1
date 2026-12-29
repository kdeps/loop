#Requires -Version 5.1
<#
.SYNOPSIS
  Install loop on Windows. It needs no Go and no administrator rights.
.DESCRIPTION
  Downloads a loop release from GitHub, checks it, and puts loop.exe and
  loop-window.exe into a folder that it adds to the PATH of the user. It adds
  a Start menu entry for the window, and installs kdeps when it is missing,
  because loop runs its agent with kdeps.
.PARAMETER BinDir
  Folder to install into. Defaults to "$env:LOCALAPPDATA\Programs\loop".
.PARAMETER Tag
  Release to install, such as v0.1.0. Defaults to the latest release.
.PARAMETER NoKdeps
  Leave kdeps alone.
.EXAMPLE
  irm https://raw.githubusercontent.com/kdeps/loop/main/install.ps1 | iex
.EXAMPLE
  & ([scriptblock]::Create((irm https://raw.githubusercontent.com/kdeps/loop/main/install.ps1))) -Tag v0.1.0
#>
[CmdletBinding()]
param(
    [string]$BinDir = "$env:LOCALAPPDATA\Programs\loop",
    [string]$Tag = "",
    [switch]$NoKdeps
)

# Everything runs in one script block: with `irm ... | iex` the script runs in
# the session of the user, where a setting would stay and `exit` would close
# the window.
& {
    param([string]$BinDir, [string]$Tag, [bool]$NoKdeps)

    $ErrorActionPreference = "Stop"
    # The progress bar of Windows PowerShell 5.1 makes a download many times slower.
    $ProgressPreference = "SilentlyContinue"
    [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12

    if (-not [Environment]::Is64BitOperatingSystem) {
        throw "loop needs a 64-bit Windows."
    }
    $arch = "amd64"
    if ($env:PROCESSOR_ARCHITECTURE -eq "ARM64" -or $env:PROCESSOR_ARCHITEW6432 -eq "ARM64") {
        $arch = "arm64"
    }

    $releases = "https://github.com/kdeps/loop/releases"
    if ($Tag) {
        if ($Tag -notmatch '^v') { $Tag = "v$Tag" }
        $from = "$releases/download/$Tag"
    } else {
        $from = "$releases/latest/download"
    }
    $asset = "loop_windows_$arch.zip"

    $work = Join-Path ([IO.Path]::GetTempPath()) ("loop-install-" + [Guid]::NewGuid().ToString("N"))
    New-Item -ItemType Directory -Path $work | Out-Null
    try {
        Write-Host "Downloading loop for Windows $arch..." -ForegroundColor Cyan
        Invoke-WebRequest -Uri "$from/$asset" -OutFile (Join-Path $work $asset) -UseBasicParsing
        Invoke-WebRequest -Uri "$from/checksums.txt" -OutFile (Join-Path $work "checksums.txt") -UseBasicParsing

        $want = $null
        foreach ($line in Get-Content (Join-Path $work "checksums.txt")) {
            $parts = $line -split '\s+', 2
            if ($parts.Count -eq 2 -and $parts[1].TrimStart('*') -eq $asset) { $want = $parts[0] }
        }
        if (-not $want) { throw "The checksums of the release do not name $asset." }
        $got = (Get-FileHash -Algorithm SHA256 (Join-Path $work $asset)).Hash
        if ($got -ne $want) { throw "The download is damaged: its checksum is wrong. Run the script again." }

        Expand-Archive -Path (Join-Path $work $asset) -DestinationPath (Join-Path $work "out") -Force
        New-Item -ItemType Directory -Path $BinDir -Force | Out-Null
        foreach ($name in "loop.exe", "loop-window.exe") {
            try {
                Copy-Item (Join-Path $work "out\$name") (Join-Path $BinDir $name) -Force
            } catch {
                throw "Could not replace $name. Close loop and run the script again."
            }
        }
    } finally {
        Remove-Item $work -Recurse -Force -ErrorAction SilentlyContinue
    }
    $version = & (Join-Path $BinDir "loop.exe") version
    Write-Host "Installed $version in $BinDir" -ForegroundColor Green

    # The PATH of the user, for new terminals, and of this session.
    $userPath = [Environment]::GetEnvironmentVariable("Path", "User")
    if (-not (($userPath -split ';') -contains $BinDir)) {
        [Environment]::SetEnvironmentVariable("Path", (($userPath.TrimEnd(';') + ";$BinDir").TrimStart(';')), "User")
        Write-Host "Added $BinDir to your PATH. Open a new terminal to use loop there."
    }
    if (-not (($env:Path -split ';') -contains $BinDir)) { $env:Path = "$env:Path;$BinDir" }

    # A Start menu entry for the window.
    try {
        $programs = [Environment]::GetFolderPath("Programs")
        $shortcut = (New-Object -ComObject WScript.Shell).CreateShortcut((Join-Path $programs "loop.lnk"))
        $shortcut.TargetPath = Join-Path $BinDir "loop-window.exe"
        $shortcut.Description = "loop, a coding agent"
        $shortcut.Save()
        Write-Host "Added loop to the Start menu."
    } catch {
        Write-Host "Could not add loop to the Start menu: $($_.Exception.Message)"
    }

    if (-not (Get-Command kdeps -ErrorAction SilentlyContinue)) {
        if ($NoKdeps) {
            Write-Host ""
            Write-Host "loop runs its agent with kdeps, which is not installed. Install it with:"
            Write-Host "  irm https://raw.githubusercontent.com/kdeps/kdeps/main/install.ps1 | iex"
        } else {
            Write-Host ""
            Write-Host "loop runs its agent with kdeps. Installing kdeps..." -ForegroundColor Cyan
            Invoke-Expression (Invoke-RestMethod "https://raw.githubusercontent.com/kdeps/kdeps/main/install.ps1")
        }
    }

    Write-Host ""
    Write-Host "Start it in a project folder:  loop"
    Write-Host "Open the window:               loop window, or loop in the Start menu"
    Write-Host "Check the setup:               loop doctor"
} $BinDir $Tag $NoKdeps.IsPresent
