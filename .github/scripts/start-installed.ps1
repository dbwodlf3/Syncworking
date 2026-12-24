# Start the installed app with empty data folders, once as a person does and once
# as Windows does. A second launch asks it to show its window, which works only
# after the page has loaded.
param([Parameter(Mandatory)][string] $App)
$ErrorActionPreference = 'Stop'

$data = Join-Path ([IO.Path]::GetTempPath()) "syncworking-$([guid]::NewGuid())"
$previous = $env:APPDATA, $env:LOCALAPPDATA
$webView = 'Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}'
$hasWebView = [bool] (Test-Path "HKLM:\SOFTWARE\WOW6432Node\$webView", "HKCU:\Software\$webView" | Where-Object { $_ })
$running = $second = $null

# Windows can show windows of its own in a program, such as its input indicator.
$user32 = Add-Type -Name User32 -PassThru -MemberDefinition @'
[DllImport("user32.dll", CharSet = CharSet.Unicode)] public static extern IntPtr FindWindow(string className, string title);
[DllImport("user32.dll")] public static extern bool IsWindowVisible(IntPtr window);
'@
function Test-Window { $user32::IsWindowVisible($user32::FindWindow('WailsWebviewWindow', 'Syncworking')) }

function Stop-Launches {
    foreach ($process in $second, $running) {
        if ($process -and !$process.HasExited) { $process.Kill(); $process.WaitForExit() }
    }
}

try {
    foreach ($options in '', '--windows-login') {
        $env:APPDATA = (New-Item -ItemType Directory -Path "$data/roaming$options").FullName
        $env:LOCALAPPDATA = (New-Item -ItemType Directory -Path "$data/local$options").FullName
        $running = [Diagnostics.Process]::Start($App, $options)
        $deadline = (Get-Date).AddMinutes(1)
        while (!(Test-Path -LiteralPath "$env:APPDATA/Syncworking/agent-api-port")) {
            if ($running.HasExited) { throw "The installed app stopped with code $($running.ExitCode)." }
            if ((Get-Date) -gt $deadline) { throw 'The installed app did not start within a minute.' }
            Start-Sleep -Milliseconds 200
        }
        if ($hasWebView) {
            if ($options) {
                Start-Sleep -Seconds 10
                if (Test-Window) { throw 'The app opened its window although Windows started it.' }
            }
            # The first page on a new machine can take longer than a launch waits for it.
            $deadline = (Get-Date).AddMinutes(4)
            do {
                if ($second -and !$second.HasExited) { $second.Kill(); $second.WaitForExit() }
                $second = [Diagnostics.Process]::Start($App)
                $opened = $second.WaitForExit(45000) -and $second.ExitCode -eq 0
            } until ($opened -or $running.HasExited -or (Get-Date) -gt $deadline)
            if (!$opened -or !(Test-Window)) { throw 'The installed app did not open its window.' }
            Write-Host "The installed app opened its window after a start with '$options'."
        } else {
            Write-Warning 'Without the WebView2 runtime, only the start of the app was checked.'
        }
        if ($running.HasExited) { throw "The installed app stopped with code $($running.ExitCode)." }
        Stop-Launches
    }
} catch {
    Get-Content -LiteralPath "$env:APPDATA/Syncworking/desktop.log" -ErrorAction SilentlyContinue | Write-Host
    throw
} finally {
    Stop-Launches
    $env:APPDATA, $env:LOCALAPPDATA = $previous
}
