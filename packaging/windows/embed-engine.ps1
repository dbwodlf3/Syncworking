param([Parameter(Mandatory)][string]$EngineDirectory)
$ErrorActionPreference = 'Stop'
# .NET resolves a relative path against another directory than PowerShell does.
$EngineDirectory = (Resolve-Path -LiteralPath $EngineDirectory).ProviderPath
$files = 'syncthing.exe','AUTHORS.txt','LICENSE.txt','README.txt','SOURCE.txt'
$paths = @($files | ForEach-Object { (Get-Item -LiteralPath (Join-Path $EngineDirectory $_)).FullName })
$checksum = Join-Path $EngineDirectory 'SHA256SUM'
$hash = (Get-FileHash -LiteralPath $paths[0] -Algorithm SHA256).Hash.ToLowerInvariant()
[IO.File]::WriteAllText($checksum, $hash)
Write-Host "SHA-256 of the engine: $hash"
$asset = Join-Path $PSScriptRoot '../../internal/desktop/engine-bundle.zip'
Compress-Archive -LiteralPath ($paths + $checksum) -DestinationPath $asset -Force
