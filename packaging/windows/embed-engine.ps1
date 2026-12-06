param([Parameter(Mandatory)][string]$EngineDirectory)
$ErrorActionPreference = 'Stop'
$files = 'syncthing.exe','AUTHORS.txt','LICENSE.txt','README.txt','SOURCE.txt'
$paths = @($files | ForEach-Object { (Get-Item -LiteralPath (Join-Path $EngineDirectory $_)).FullName })
$checksum = Join-Path $EngineDirectory 'SHA256SUM'
[IO.File]::WriteAllText($checksum, (Get-FileHash -LiteralPath $paths[0] -Algorithm SHA256).Hash.ToLowerInvariant())
$asset = Join-Path $PSScriptRoot '../../internal/desktop/engine-bundle.zip'
Compress-Archive -LiteralPath ($paths + $checksum) -DestinationPath $asset -Force
