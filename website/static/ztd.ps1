# Copyright (c) 2026 Lateralus Labs, LLC.
# Use of this source code is governed by the Business Source License
# included in the LICENSE file.
#
# As of the Change Date listed in the LICENSE file, this software is
# released under the Apache License, Version 2.0.
#
# Downloads the ztd binary for this host as .\ztd.exe in the current location. Nothing is installed: no
# package, service, PATH entry, registry key, or system directory is touched, and deleting the file removes
# it. The version comes from https://zerotrustdata.io/latest.json, or from ZTD_VERSION when that is set; the
# binary and its checksum are then both fetched from that one pinned version. Set ZTD_OVERWRITE=1 to replace
# an existing ztd.exe. Never requires Administrator. On Linux and macOS, use ztd.sh instead.

$ErrorActionPreference = 'Stop'
$architecture = $Env:PROCESSOR_ARCHITECTURE.ToLower()
if ($architecture -notin @('amd64', 'arm64')) {
    throw "Unsupported architecture: $architecture"
}
if (Test-Path ./ztd.exe -PathType Container) {
    throw 'ztd.exe is a directory; refusing to replace it'
}
if ((Test-Path ./ztd.exe) -and $Env:ZTD_OVERWRITE -ne '1') {
    throw 'ztd.exe already exists; set ZTD_OVERWRITE=1 to replace it'
}
$baseUrl = 'https://zerotrustdata.io'
# Accepts X.Y.Z with an optional prerelease suffix. \z (end of string) is used instead of $ so a trailing newline cannot match.
$versionPattern = '^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?\z'
if ($Env:ZTD_VERSION) {
    $version = $Env:ZTD_VERSION
    if ($version -cnotmatch $versionPattern) { throw "Invalid ZTD_VERSION: $version (expected X.Y.Z or X.Y.Z-prerelease)" }
} else {
    $pointer = Invoke-RestMethod -Uri "$baseUrl/latest.json" -UseBasicParsing
    if ($pointer -is [string]) { $pointer = $pointer | ConvertFrom-Json }
    $version = [string]$pointer.version
    if ($version -cnotmatch $versionPattern) { throw 'latest.json does not name a valid release version; nothing was written' }
}
Write-Host "Downloading ztd $version"
$binary = "ztd-windows-$architecture.exe"
$binaryUrl = "$baseUrl/v/$version/$binary"
$temporaryBinary = New-TemporaryFile
$temporaryChecksum = New-TemporaryFile
try {
    Invoke-WebRequest -Uri $binaryUrl -OutFile $temporaryBinary -UseBasicParsing
    Invoke-WebRequest -Uri "$binaryUrl.sha256" -OutFile $temporaryChecksum -UseBasicParsing
    $checksumText = (Get-Content $temporaryChecksum -Raw)
    if (-not $checksumText -or -not $checksumText.Trim()) { throw "Malformed checksum file for $binary (empty)" }
    $checksumLines = @($checksumText.Trim() -split "`r?`n" | Where-Object { $_.Trim() -ne '' })
    if ($checksumLines.Count -ne 1) { throw "Malformed checksum file for $binary (expected one line)" }
    $expected = $checksumText.Trim().Split(' ', [System.StringSplitOptions]::RemoveEmptyEntries)[0].ToLower()
    if ($expected -notmatch '^[0-9a-f]{64}$') { throw "Malformed checksum file for $binary (expected 64 hex characters)" }
    $actual = (Get-FileHash $temporaryBinary -Algorithm SHA256).Hash.ToLower()
    if ($expected -ne $actual) { throw 'Checksum verification failed; nothing was written' }
    if (Test-Path ./ztd.exe) {
        Write-Warning 'Replacing existing .\ztd.exe (ZTD_OVERWRITE=1); it was not checked as a previous ztd download'
    }
    Copy-Item $temporaryBinary ./ztd.exe -Force
    Write-Host 'Downloaded .\ztd.exe'
    Write-Host 'Nothing was installed. Run it in place; delete the file to remove it.'
} finally {
    Remove-Item $temporaryBinary, $temporaryChecksum -Force -ErrorAction SilentlyContinue
}
