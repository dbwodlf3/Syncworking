[CmdletBinding()]
param(
    [Parameter(Mandatory)]
    [ValidatePattern('^\d{1,3}\.\d{1,3}\.\d{1,5}$')]
    [string] $Version,

    [Parameter(Mandatory)]
    [string] $PackageDir,

    [Parameter(Mandatory)]
    [string] $WixBin,

    [string] $OutputDir = (Join-Path $PSScriptRoot '../../dist')
)

$ErrorActionPreference = 'Stop'
$versionParts = [version] $Version
if ($versionParts.Major -gt 255 -or $versionParts.Minor -gt 255 -or $versionParts.Build -gt 65535) {
    throw 'Windows Installer requires a version between 0.0.0 and 255.255.65535.'
}

$packagePath = (Resolve-Path -LiteralPath $PackageDir).Path
$wixPath = (Resolve-Path -LiteralPath $WixBin).Path
$outputPath = (New-Item -ItemType Directory -Path $OutputDir -Force).FullName
$msiPath = Join-Path $outputPath "Syncworking-v$Version-windows-amd64.msi"
$objectPath = Join-Path ([IO.Path]::GetTempPath()) "Syncworking-$([guid]::NewGuid()).wixobj"

try {
    & (Join-Path $wixPath 'candle.exe') -nologo -arch x64 "-dAppVersion=$Version" "-dPackageDir=$packagePath" -out $objectPath (Join-Path $PSScriptRoot 'Syncworking.wxs')
    if ($LASTEXITCODE -ne 0) {
        throw "WiX candle exited with code $LASTEXITCODE."
    }

    # ICE61 warns about replacing a same-version build. ICE91 warns about per-user paths.
    & (Join-Path $wixPath 'light.exe') -nologo -ext WixUIExtension -cultures:en-us -spdb -sice:ICE61 -sice:ICE91 -out $msiPath $objectPath
    if ($LASTEXITCODE -ne 0) {
        throw "WiX light exited with code $LASTEXITCODE."
    }
}
finally {
    if (Test-Path -LiteralPath $objectPath) {
        Remove-Item -LiteralPath $objectPath
    }
}
