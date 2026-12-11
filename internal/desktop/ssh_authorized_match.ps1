# Called by the receiving user to match a protected Windows public key list.
# The elevated process only returns an index into this request's salted hashes.
$ErrorActionPreference = 'Stop'
$read = {
    $ErrorActionPreference = 'Stop'
    $env:PSModulePath = [IO.Path]::Combine($PSHOME, 'Modules')
    $hints = [Text.Encoding]::UTF8.GetString([Convert]::FromBase64String('__PUBLIC_HINTS__')) | ConvertFrom-Json
    $salt = [Convert]::FromBase64String($hints.Salt)
    $file = [IO.Path]::Combine([Environment]::GetFolderPath('CommonApplicationData'), 'ssh', 'administrators_authorized_keys')
    $info = [IO.FileInfo]::new($file)
    if (!$info.Exists -or $info.Length -gt 1MB -or ($info.Attributes -band [IO.FileAttributes]::ReparsePoint)) { exit 1 }
    $keygen = [IO.Path]::Combine([Environment]::SystemDirectory, 'OpenSSH', 'ssh-keygen.exe')
    $sha = [Security.Cryptography.SHA256]::Create()
    foreach ($line in (& $keygen -l -E sha256 -f $file 2>$null)) {
        if ($line -match '^\d+\s+(SHA256:[A-Za-z0-9+/]+)\s') {
            $hash = $sha.ComputeHash([byte[]]($salt + [Text.Encoding]::ASCII.GetBytes($Matches[1])))
            $i = [Array]::IndexOf($hints.Hints, [Convert]::ToBase64String($hash))
            if ($i -ge 0) { exit (2000 + $i) }
        }
    }
    exit 1
}
try {
    $env:PSModulePath = [IO.Path]::Combine($PSHOME, 'Modules')
    $encoded = [Convert]::ToBase64String([Text.Encoding]::Unicode.GetBytes($read.ToString()))
    $child = Start-Process -FilePath ([IO.Path]::Combine($PSHOME, 'powershell.exe')) -WorkingDirectory $PSHOME -Verb RunAs -WindowStyle Hidden -ArgumentList ('-NoLogo -NoProfile -NonInteractive -EncodedCommand ' + $encoded) -Wait -PassThru
    exit $child.ExitCode
} catch {
    if ($_.Exception.GetBaseException().NativeErrorCode -eq 1223) { exit 1223 }
    exit 1
}
