$ErrorActionPreference = "Stop"
Set-Location (Split-Path -Parent $PSScriptRoot)

$verMatch = Select-String -Path "internal\alpaca\server.go" -Pattern 'DriverVersion = "([^"]+)"'
$version = $verMatch.Matches[0].Groups[1].Value
$tag = "v$version"

New-Item -ItemType Directory -Force -Path "dist" | Out-Null

Write-Host "==> [1/3] Building QHY-QFocuser-Desktop.exe ($tag)..."
$env:GOOS = "windows"
$env:GOARCH = "amd64"
$env:CGO_ENABLED = "0"
go build -trimpath -ldflags="-s -w -H=windowsgui" -o "dist\QHY-QFocuser-Desktop.exe" .\cmd\qfocuser-alpaca

Write-Host "==> [2/3] Embedding compressed payload & building Setup Installer ($tag)..."
$inBytes = [System.IO.File]::ReadAllBytes((Resolve-Path "dist\QHY-QFocuser-Desktop.exe"))
$outStream = [System.IO.File]::Create("cmd\qfocuser-setup\payload\app.exe.gz")
$gzip = New-Object System.IO.Compression.GZipStream($outStream, [System.IO.Compression.CompressionLevel]::Optimal)
$gzip.Write($inBytes, 0, $inBytes.Length)
$gzip.Close()
$outStream.Close()
Copy-Item "README.md" "cmd\qfocuser-setup\payload\README.md" -Force

try {
    go build -trimpath -ldflags="-s -w -H=windowsgui" -o "dist\QHY-QFocuser-Setup-$tag-x64.exe" .\cmd\qfocuser-setup
} finally {
    Remove-Item "cmd\qfocuser-setup\payload\app.exe.gz", "cmd\qfocuser-setup\payload\README.md" -ErrorAction SilentlyContinue
}

Write-Host "==> [3/3] Packaging Portable ZIP..."
$stage = "dist\_portable_stage\QHY-QFocuser-Desktop"
Remove-Item "dist\_portable_stage", "dist\QHY-QFocuser-Desktop-$tag-portable-win-x64.zip" -Recurse -Force -ErrorAction SilentlyContinue
New-Item -ItemType Directory -Force -Path $stage | Out-Null
Copy-Item "dist\QHY-QFocuser-Desktop.exe", "README.md" -Destination $stage
Compress-Archive -Path "dist\_portable_stage\QHY-QFocuser-Desktop" -DestinationPath "dist\QHY-QFocuser-Desktop-$tag-portable-win-x64.zip"
Remove-Item "dist\_portable_stage" -Recurse -Force

Get-FileHash "dist\QHY-QFocuser-Setup-$tag-x64.exe", "dist\QHY-QFocuser-Desktop-$tag-portable-win-x64.zip", "dist\QHY-QFocuser-Desktop.exe" -Algorithm SHA256
