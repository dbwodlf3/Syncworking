# Run every Go test. A test may be skipped only for a tool that this job does
# not have. It then names the SYNCWORKING_TEST_ variable that would supply it.
$ErrorActionPreference = 'Stop'

# OpenSSH and the cleanup tests need the long path to the private temp folder.
$env:TEMP = $env:TMP = Join-Path ([Environment]::GetFolderPath('LocalApplicationData')) 'Temp'

$output = @{}
$unexpected = @()
go test -mod=readonly -count=1 -timeout 20m -json @args ./... | ForEach-Object {
    $testEvent = $_ | ConvertFrom-Json
    $test = "$($testEvent.Package) $($testEvent.Test)"
    switch ($testEvent.Action) {
        'output' {
            if ($testEvent.Test) { $output[$test] += $testEvent.Output } else { Write-Host -NoNewline $testEvent.Output }
        }
        'build-output' { Write-Host -NoNewline $testEvent.Output }
        'pass' { $output.Remove($test) }
        'skip' {
            if (!$testEvent.Test) { break }
            Write-Host -NoNewline $output[$test]
            $tools = [regex]::Matches($output[$test], 'SYNCWORKING_TEST_[A-Z_]+').Value
            if (!$tools -or ($tools | Where-Object { Test-Path "env:$_" })) { $unexpected += $test }
            $output.Remove($test)
        }
    }
}
$exitCode = $LASTEXITCODE
# What is left belongs to tests that failed or never finished.
$output.Keys | Sort-Object | ForEach-Object { Write-Host "--- $_"; Write-Host -NoNewline $output[$_] }
if ($exitCode -ne 0) { exit $exitCode }
if ($unexpected) { throw "Skipped without naming a missing tool: $($unexpected -join ', ')" }
