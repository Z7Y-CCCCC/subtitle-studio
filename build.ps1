param([string]$Output = 'SubtitleStudio.exe')
$ErrorActionPreference = 'Stop'
Push-Location -LiteralPath $PSScriptRoot
try {
    go test ./...
    if ($LASTEXITCODE -ne 0) { throw 'Go tests failed.' }
    go build -trimpath -tags production -ldflags '-H windowsgui' -o $Output .
    if ($LASTEXITCODE -ne 0) { throw 'Desktop build failed.' }
    Get-Item -LiteralPath $Output | Select-Object Name,Length,FullName
} finally {
    Pop-Location
}
