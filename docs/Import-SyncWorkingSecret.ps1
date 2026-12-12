# Load a received value into this PowerShell process and its future children.
[CmdletBinding()]
param(
    [Parameter(Mandatory)][ValidatePattern('\A[a-f0-9]{32}-[a-z0-9_-]{1,31}\z')][string]$FolderId,
    [Parameter(Mandatory)][ValidatePattern('\A[A-Za-z_][A-Za-z0-9_]{0,95}\z')][string]$Name
)

$ErrorActionPreference = 'Stop'
if ($null -ne [Environment]::GetEnvironmentVariable($Name, 'Process')) {
    throw 'The process already has a variable with that name.'
}
Add-Type -AssemblyName System.Security
$directory = Join-Path $env:LOCALAPPDATA "Syncworking\secrets\$FolderId"
$path = Join-Path $directory ("env-" + $Name.ToUpperInvariant() + ".dpapi")
$encrypted = [IO.File]::ReadAllBytes($path)
$plain = [Security.Cryptography.ProtectedData]::Unprotect($encrypted, $null, 'CurrentUser')
try {
    [Environment]::SetEnvironmentVariable($Name, [Text.Encoding]::UTF8.GetString($plain), 'Process')
} finally {
    [Array]::Clear($plain, 0, $plain.Length)
}
