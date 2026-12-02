param(
    [string]$Output = (Join-Path $PSScriptRoot 'dist\SubtitleStudio-Windows-x64.zip'),
    [string]$Cache = (Join-Path $env:TEMP 'subtitle-studio-portable-cache'),
    [string]$Wheelhouse = ''
)
$ErrorActionPreference = 'Stop'
$ErrorView = 'ConciseView'
$pythonName = 'python-3.13.17-embed-amd64.zip'
$expected = '9e35319bffedab8b36ad44d8f377cb4f1733bcec257a0b6d04d94f01486ddb38'
$target = [IO.Path]::GetFullPath($Output)
$Cache = [IO.Path]::GetFullPath($Cache)
if (Test-Path -LiteralPath $target) { throw "The output already exists: $target" }
$stage = Join-Path $Cache ('portable-' + [guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $stage -Force | Out-Null
try {
    $work = Join-Path $stage 'SubtitleStudio'
    $runtime = Join-Path $work 'runtime\python'
    New-Item -ItemType Directory -Path $runtime -Force | Out-Null
    $source = Join-Path $Cache $pythonName
    if (!(Test-Path -LiteralPath $source)) {
        Invoke-WebRequest -Uri ('https://www.python.org/ftp/python/3.13.17/' + $pythonName) -OutFile $source -TimeoutSec 180
    }
    if ((Get-FileHash -Algorithm SHA256 -LiteralPath $source).Hash -ine $expected) {
        throw "Python archive SHA-256 does not match: $source"
    }
    Expand-Archive -LiteralPath $source -DestinationPath $runtime
    $pth = Join-Path $runtime 'python313._pth'
    @('python313.zip', '.', 'Lib\site-packages', 'import site') | Set-Content -Encoding ascii -LiteralPath $pth
    $args = @('-3.13','-m','pip','install','--disable-pip-version-check','--no-compile','--only-binary=:all:',
              '--target',(Join-Path $runtime 'Lib\site-packages'),'-r',(Join-Path $PSScriptRoot 'requirements-portable.txt'))
    if ($Wheelhouse) {$args += @('--no-index','--find-links',[IO.Path]::GetFullPath($Wheelhouse))}
    & py @args
    if ($LASTEXITCODE -ne 0) { throw 'Failed to assemble the pinned Python packages.' }
    & (Join-Path $runtime 'python.exe') -I -c "import httpx, yt_dlp, ssl; print('Portable Python imports OK')"
    if ($LASTEXITCODE -ne 0) { throw 'Bundled Python failed its import check.' }
    $tools = Join-Path $work 'tools'
    New-Item -ItemType Directory -Path $tools | Out-Null
    @('srt_codec.py','subtitle_context.py','url_to_srt.py','voicetransl_full.py') | ForEach-Object {
        Copy-Item -LiteralPath (Join-Path $PSScriptRoot ('tools\' + $_)) -Destination $tools
    }
    Copy-Item -LiteralPath (Join-Path $PSScriptRoot 'START-HERE.txt') -Destination $work
    & (Join-Path $PSScriptRoot 'build.ps1') -Output (Join-Path $work 'SubtitleStudio.exe')
    if ($LASTEXITCODE -ne 0) { throw 'Desktop build failed.' }
    New-Item -ItemType Directory -Path (Split-Path -Parent $target) -Force | Out-Null
    $archive = Join-Path $stage 'portable.zip'
    [IO.Compression.ZipFile]::CreateFromDirectory($work, $archive, [IO.Compression.CompressionLevel]::Optimal, $true)
    Move-Item -LiteralPath $archive -Destination $target
    Get-FileHash -Algorithm SHA256 -LiteralPath $target | Format-List
} finally {
    if ((Split-Path -Parent ([IO.Path]::GetFullPath($stage))) -eq $Cache -and (Split-Path -Leaf $stage) -match '^portable-[a-f0-9]{32}$') {
        Remove-Item -LiteralPath $stage -Recurse -Force -ErrorAction SilentlyContinue
    }
}
