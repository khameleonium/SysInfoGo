# Cross-compiles SysInfoGo for every supported target into .\dist\
# Usage:  pwsh ./build_all.ps1   (or  powershell -File build_all.ps1)

$ErrorActionPreference = "Stop"

$version = (git describe --tags --always 2>$null)
if (-not $version) { $version = "dev" }
$version = $version -replace '^v', ''   # tags are vX.Y.Z, main.version wants X.Y.Z
$ldflags = "-s -w -X main.version=$version"

$targets = @(
    @{ os = "windows"; arch = "amd64"; out = "sysinfogo_windows_amd64.exe" },
    @{ os = "windows"; arch = "arm64"; out = "sysinfogo_windows_arm64.exe" },
    @{ os = "linux";   arch = "amd64"; out = "sysinfogo_linux_amd64" },
    @{ os = "linux";   arch = "arm64"; out = "sysinfogo_linux_arm64" },
    @{ os = "darwin";  arch = "amd64"; out = "sysinfogo_darwin_amd64" },
    @{ os = "darwin";  arch = "arm64"; out = "sysinfogo_darwin_arm64" }
)

New-Item -ItemType Directory -Force -Path dist | Out-Null

foreach ($t in $targets) {
    Write-Host "Building $($t.os)/$($t.arch) -> dist/$($t.out)"
    $env:GOOS = $t.os
    $env:GOARCH = $t.arch
    $env:CGO_ENABLED = "0"
    go build -trimpath -ldflags $ldflags -o "dist/$($t.out)" ./cmd/sysinfogo
}

Remove-Item Env:GOOS, Env:GOARCH, Env:CGO_ENABLED
Write-Host "`nDone. Artifacts in .\dist\  (version: $version)"
