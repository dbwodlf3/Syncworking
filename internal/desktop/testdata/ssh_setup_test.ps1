# Exercise the fixed setup block with local fixtures. All Windows capability,
# service, process, network and firewall commands used by setup are replaced.
$ErrorActionPreference = 'Stop'
$scenario = $env:SYNCWORKING_SSH_TEST
$tokens = $null
$parseErrors = $null
$ast = [Management.Automation.Language.Parser]::ParseFile((Resolve-Path 'openssh_setup.ps1').Path, [ref]$tokens, [ref]$parseErrors)
if ($parseErrors.Count) { throw 'Invalid setup script' }
$assignment = $ast.Find({ param($n) $n -is [Management.Automation.Language.AssignmentStatementAst] -and $n.Left.Extent.Text -eq '$configure' }, $true)
$setup = $assignment.Right.Expression.ScriptBlock.GetScriptBlock()
$imagePath = [IO.Path]::Combine([Environment]::SystemDirectory, 'OpenSSH', 'sshd.exe')
$rules = @{}
$script:state = if ($scenario -in 'fresh','fresh-existing','fresh-custom','restart') { 'NotPresent' } else { 'Installed' }
$script:created = 0
$script:changed = 0
$script:started = 0
$listenPort = if ($scenario -in 'custom-port','changed-port') { 2222 } else { 22 }

function Add-FixtureRule($name, $port, $app, $scope) {
    $rules[$name] = [pscustomobject]@{
        Name=$name; Port=$port; Program=$app; Service='Any'; Scope=$scope; Protocol='TCP'
        Enabled='True'; Action='Allow'; Direction='Inbound'; PolicyStoreSourceType='Local'
    }
}
if ($scenario -in 'fresh-existing','disabled','custom-port') {
    Add-FixtureRule 'OpenSSH-Server-In-TCP' 22 'Any' '192.0.2.1'
}
if ($scenario -eq 'disabled') { $rules['OpenSSH-Server-In-TCP'].Enabled = 'False' }
if ($scenario -in 'custom-scope','fresh-custom','blocked') {
    Add-FixtureRule 'Operator-SSH' '20-30' 'Any' '192.0.2.1'
    if ($scenario -eq 'blocked') { $rules['Operator-SSH'].Action = 'Block' }
}
if ($scenario -eq 'changed-port') { Add-FixtureRule 'Syncworking-OpenSSH-In-TCP' 22 $imagePath '192.0.2.1' }
Add-FixtureRule 'OtherApplication' $listenPort 'fixture-other.exe' 'Any'

function Get-WindowsCapability { [pscustomobject]@{State=$script:state} }
function Add-WindowsCapability {
    $script:state = 'Installed'
    if (!$rules.ContainsKey('OpenSSH-Server-In-TCP')) { Add-FixtureRule 'OpenSSH-Server-In-TCP' 22 'Any' 'Any' }
    [pscustomobject]@{RestartNeeded=($scenario -eq 'restart')}
}
function Get-CimInstance {
    param($ClassName, $Filter)
    if ($ClassName -ne 'Win32_Service' -or $Filter -ne "Name='sshd'") { throw 'Unexpected service query' }
    $path = if ($scenario -eq 'wrong-service') { 'fixture-other.exe' } else { $imagePath }
    [pscustomobject]@{ProcessId=42; PathName=$path}
}
function Get-Process { param($Id); if ($Id -ne 42) { throw 'Unexpected PID' }; [pscustomobject]@{Path=$imagePath} }
function Set-Service { param($Name,$StartupType); if ($scenario -eq 'wrong-service' -or $Name -ne 'sshd' -or $StartupType -ne 'Automatic') { throw 'Unexpected service change' } }
function Start-Service { param($Name); if ($Name -ne 'sshd') { throw 'Unexpected service' }; $script:started++ }
function Start-Sleep {}
function Get-NetTCPConnection {
    param($State)
    if ($State -ne 'Listen') { throw 'Unexpected socket query' }
    [pscustomobject]@{OwningProcess=11; LocalAddress='0.0.0.0'; LocalPort=22}
    [pscustomobject]@{OwningProcess=42; LocalAddress='127.0.0.1'; LocalPort=22}
    if ($scenario -ne 'loopback') {
        [pscustomobject]@{OwningProcess=42; LocalAddress='0.0.0.0'; LocalPort=$listenPort}
    }
}
function Get-NetFirewallRule {
    param([Parameter(ValueFromPipeline)]$filter, $PolicyStore, [switch]$TracePolicyStore)
    process {
        if ($filter) { $rules[$filter.Name] }
        else {
            $rules.Values | Where-Object { $scenario -ne 'group-policy' -or $PolicyStore -ne 'ActiveStore' -or $_.Name -ne 'Syncworking-OpenSSH-In-TCP' }
        }
    }
}
function Get-NetFirewallPortFilter {
    param([Parameter(ValueFromPipeline)]$rule, $PolicyStore)
    process {
        $records = if ($rule) { $rule } else { $rules.Values }
        foreach ($r in $records) { [pscustomobject]@{Name=$r.Name; Protocol=$r.Protocol; LocalPort=$r.Port} }
    }
}
function Get-NetFirewallApplicationFilter {
    param([Parameter(ValueFromPipeline)]$rule, $PolicyStore)
    process { if ($rule) { $rule } else { $rules.Values } }
}
function Get-NetFirewallServiceFilter {
    param([Parameter(ValueFromPipeline)]$rule, $PolicyStore)
    process { if ($rule) { $rule } else { $rules.Values } }
}
function Test-Scope($RemoteAddress, $Profile, $Program) {
    if ($RemoteAddress -ne 'LocalSubnet' -or ($Profile -join ',') -ne 'Private,Domain' -or $Program -ne $imagePath) { throw 'Unexpected firewall scope' }
}
function Set-NetFirewallRule {
    param($Name, $PolicyStore, $LocalPort)
    if ($Name -ne 'Syncworking-OpenSSH-In-TCP' -or $PolicyStore -ne 'PersistentStore' -or $LocalPort -ne $listenPort) { throw 'Unexpected port repair' }
    $rules[$Name].Port = $LocalPort
    $script:changed++
}
function Remove-NetFirewallRule {
    param([Parameter(ValueFromPipeline)]$rule)
    process {
        if ($rule.Name -ne 'OpenSSH-Server-In-TCP' -or $scenario -notin 'fresh','fresh-custom','restart') { throw 'Removed an existing operator rule' }
        $rules.Remove($rule.Name)
    }
}
function New-NetFirewallRule {
    param($Name, $DisplayName, $Direction, $Action, $Protocol, $LocalPort, $Program, $RemoteAddress, $Profile)
    if ($rules.ContainsKey($Name) -or $Name -ne 'Syncworking-OpenSSH-In-TCP' -or $Direction -ne 'Inbound' -or $Action -ne 'Allow' -or $Protocol -ne 'TCP' -or $LocalPort -ne $listenPort) { throw 'Unexpected firewall rule' }
    Test-Scope $RemoteAddress $Profile $Program
    Add-FixtureRule $Name $LocalPort $Program $RemoteAddress
    $script:created++
}
foreach ($attempt in 1,2) {
    $result = & $setup
    if ($result -ne $listenPort -or $script:started -ne $attempt) { throw 'Unexpected listener result' }
}
$wantChanges = [int]($scenario -eq 'changed-port')
$wantCreates = [int]($scenario -in 'installed-missing','fresh','custom-port')
if ($changed -ne $wantChanges -or $created -ne $wantCreates) { throw 'Unexpected firewall writes on setup or retry' }
