$ErrorActionPreference = 'Stop'

function Get-InstallerVersion([string] $Tag) {
    if ($Tag -cnotmatch '^v(0|[1-9][0-9]{0,2})\.(0|[1-9][0-9]{0,2})\.(0|[1-9][0-9]{0,4})$') { return }
    $version = [version] $Tag.Substring(1)
    if ($version.Major -le 255 -and $version.Minor -le 255 -and $version.Build -le 65535) {
        return $version
    }
}

$tag = $env:GITHUB_REF_NAME
if ($env:GITHUB_EVENT_NAME -eq 'workflow_dispatch') {
    $tags = @(git tag --list 'v*')
    if ($LASTEXITCODE -ne 0) { throw 'Could not list Git tags.' }

    $requested = ([string] $env:REQUESTED_VERSION).Trim()
    if ($requested) {
        $tag = 'v' + ($requested -creplace '^v', '')
        if ($tags -ccontains $tag) { throw "Tag $tag already exists. Enter an unused version." }
    } else {
        $latest = [version] '0.0.0'
        foreach ($existingTag in $tags) {
            $version = Get-InstallerVersion $existingTag
            if ($version -gt $latest) { $latest = $version }
        }
        $tag = "v$($latest.Major).$($latest.Minor).$($latest.Build + 1)"
    }
}

if ($null -eq (Get-InstallerVersion $tag)) {
    throw "Cannot release '$tag'. Enter a vMAJOR.MINOR.PATCH version within the Windows Installer limit of 255.255.65535."
}
Write-Host "Selected release tag $tag"
"tag=$tag" >> $env:GITHUB_OUTPUT
