#requires -Version 7.4
#requires -RunAsAdministrator
# Puts on this computer what VPS Control leaves on Windows, and lets the real vps-setup.exe remove it. The tests in
# cmd/vps-setup have a computer that is only made up. Here the service, the registry, the firewall and Hyper-V are real.
#
#   deploy/test-windows.ps1 -Setup vps-setup.exe -Agent vps-agent.exe -Connect vps-connect.exe -Command vps.exe [-Alone]
#
# With -Alone each trace comes and goes by itself. Without it all of them are there together, and one file is in use.
# Only for a computer that is thrown away afterwards. No virtual machine starts here, so the installation is not tested.
param(
  [Parameter(Mandatory)][string]$Setup,
  [Parameter(Mandatory)][string]$Agent,
  [Parameter(Mandatory)][string]$Connect,
  [Parameter(Mandatory)][string]$Command,
  [switch]$Alone
)
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
Set-StrictMode -Version Latest
if ($env:CI -ne 'true') { throw 'This changes Windows everywhere. It is only for a computer that is thrown away (then set CI=true)' }
$Setup, $Agent, $Connect, $Command = $Setup, $Agent, $Connect, $Command | ForEach-Object { (Resolve-Path -LiteralPath $_).Path }

$settings = "$env:ProgramData\VPS Control"
$otherHome = "$env:SystemDrive\VPS Control" # for VPSs on another drive. Setup looks at the top of each one, also of this one
$origins = 'HKLM:\SOFTWARE\VPS Control' # which folders setup has made
$programs = "$env:ProgramFiles\VPS Control"
$agentFolder = "$env:ProgramFiles\VPS Agent"
$account = 'NT SERVICE\vps-agent'
$agentSid = [regex]::Match((sc.exe showsid vps-agent | Out-String), 'S-1-5-80[-0-9]+').Value # the same on every Windows
if (-not $agentSid) { throw 'Windows does not say which number the account of the service has' }
$agentProfile = "$env:SystemRoot\ServiceProfiles\vps-agent", "HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion\ProfileList\$agentSid"
$profileTask = 'vps-agent profile'
$environment = 'SYSTEM\CurrentControlSet\Control\Session Manager\Environment'
$apps = 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall'
$run = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Run'
$approved = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved\Run'
$firewall = 'HKLM:\SYSTEM\CurrentControlSet\Services\SharedAccess\Parameters\FirewallPolicy\FirewallRules'
# Hyper-V Administrators and Performance Monitor Users, by the names that this Windows has for them
$groups = 'S-1-5-32-578', 'S-1-5-32-558' | ForEach-Object { ([Security.Principal.SecurityIdentifier]$_).Translate([Security.Principal.NTAccount]).Value.Split('\')[1] }

function Say($text) { Write-Host "`n=== $text" }

# Setup runs vps-setup, which has to end with this code, and to say all of this.
function Setup([int]$code, [string[]]$arguments, [string]$program = $Setup, [string[]]$says = @()) {
  $watch = [Diagnostics.Stopwatch]::StartNew()
  $output = & $program @arguments 2>&1 | Out-String
  $ended = $LASTEXITCODE
  Write-Host ("vps-setup {0}: {1}, after {2:N0} s" -f ($arguments -join ' '), $ended, $watch.Elapsed.TotalSeconds)
  if ($ended -ne $code) { throw "It ended with $ended, and should end with ${code}:`n$output" }
  foreach ($text in $says) {
    if (-not ($output -replace '\s+', ' ').Contains($text)) { throw "It does not say '$text':`n$output" }
  }
}

function Put([string[]]$paths, [string]$text = 'x') {
  foreach ($path in $paths) {
    New-Item -ItemType Directory -Force (Split-Path $path) | Out-Null
    Set-Content -LiteralPath $path -Value $text -NoNewline
  }
}

# Own makes a folder as setup does, see folders in cmd/vps-setup: only administrators and Windows itself have rights there, and
# the registry knows the secret in it. Without that, setup leaves the folder alone.
function Own($folder) {
  if (Test-Path -LiteralPath "$folder\origin") { return }
  New-Item -ItemType Directory $folder | Out-Null
  icacls.exe $folder /setowner '*S-1-5-32-544' | Out-Null
  if ($LASTEXITCODE -ne 0) { throw 'Could not give the folder to administrators' }
  icacls.exe $folder /inheritance:r /grant:r '*S-1-5-18:(OI)(CI)F' '*S-1-5-32-544:(OI)(CI)F' | Out-Null
  if ($LASTEXITCODE -ne 0) { throw 'Could not make the folder private' }
  $secret = [Convert]::ToHexString([Security.Cryptography.RandomNumberGenerator]::GetBytes(16))
  Put "$folder\origin" $secret
  Value $origins (Hash $secret) $folder
}

function Hash([string]$secret) {
  [Convert]::ToHexString([Security.Cryptography.SHA256]::HashData([Text.Encoding]::UTF8.GetBytes($secret))).ToLowerInvariant()
}

function Settings([string[]]$names) {
  Own $settings
  if ($names) { Put ($names | ForEach-Object { "$settings\$_" }) }
}

function Value($key, $name, $value) {
  if (-not (Test-Path $key)) { New-Item -Force $key | Out-Null }
  New-ItemProperty -Force -Path $key -Name $name -Value $value | Out-Null
}

# Key is a key file for a VPS that does not exist.
function Key {
  $keys = 1..2 | ForEach-Object { [Convert]::ToBase64String([Security.Cryptography.RandomNumberGenerator]::GetBytes(32)) }
  "[Interface]`nPrivateKey = $($keys[0])`nAddress = 10.213.75.2/32`n`n[Peer]`nPublicKey = $($keys[1])`nEndpoint = 127.0.0.1:9`n"
}

function AgentFiles {
  New-Item -ItemType Directory -Force $agentFolder | Out-Null
  Copy-Item $Agent "$agentFolder\vps-agent.exe"
  Put "$agentFolder\agent.conf" (Key)
  Put "$agentFolder\agent.json" '{"vmName":"vps","limitCPU":2,"limitMemoryGB":4}'
  Put "$agentFolder\agent.log" ''
}

function Service($name, $program, $arguments = '') {
  New-Service -Name $name -BinaryPathName ("`"$program`" $arguments".Trim()) -StartupType Manual | Out-Null
}

function AgentService {
  Service vps-agent "$agentFolder\vps-agent.exe"
  sc.exe config vps-agent obj= $account | Out-Null
  if ($LASTEXITCODE -ne 0) { throw 'The service did not get its account' }
  icacls.exe "$agentFolder\agent.log" /grant "$($account):(M)" | Out-Null
  if ($LASTEXITCODE -ne 0) { throw 'The service may not write its log' }
}

# AgentAsksHyperV lets the service run the script that asks Hyper-V. The agent does that when it has reached a VPS, and there
# is none here. Afterwards Windows can hold the profile of the service for minutes, which has stopped a removal on a real PC.
function AgentAsksHyperV {
  Copy-Item "$PSScriptRoot\..\internal\agent\hyperv.ps1" $agentFolder
  $key = 'HKLM:\SYSTEM\CurrentControlSet\Services\vps-agent'
  New-ItemProperty $key -Name Environment -PropertyType MultiString -Value 'VPS_AGENT_REQUEST={"action":"status","vmName":"other"}' | Out-Null
  AgentProgram "$env:SystemRoot\System32\cmd.exe /c powershell.exe -NoProfile -NonInteractive -ExecutionPolicy Bypass -File `"$agentFolder\hyperv.ps1`" >`"$agentFolder\agent.log`" 2>&1"
  try { Start-Service vps-agent } catch { } # it is no service, so Windows says that it did not start
  for ($try = 1; ($said = Get-Content -Raw "$agentFolder\agent.log") -notmatch '"vmName":"other"'; $try++) {
    if ($try -ge 60) { throw "The service could not ask Hyper-V: $said" }
    Start-Sleep -Seconds 1
  }
  Remove-ItemProperty $key -Name Environment
  AgentProgram "`"$agentFolder\vps-agent.exe`""
}

function AgentProgram($command) {
  $result = Get-CimInstance Win32_Service -Filter "Name='vps-agent'" | Invoke-CimMethod -MethodName Change -Arguments @{ PathName = $command }
  if ($result.ReturnValue -ne 0) { throw "Could not change the service: $($result.ReturnValue)" }
}

function Machine($name, $folder) {
  New-Item -ItemType Directory -Force $folder | Out-Null
  New-VHD -Path "$folder\disk.vhdx" -SizeBytes 1GB -Dynamic | Out-Null
  New-VM -Name $name -Generation 2 -Path $folder -VHDPath "$folder\disk.vhdx" -MemoryStartupBytes 512MB | Out-Null
}

# RawPath is the PATH of this computer with what Windows replaces still in it, and its kind.
function RawPath {
  $key = [Microsoft.Win32.Registry]::LocalMachine.OpenSubKey($environment)
  try { [pscustomobject]@{ Value = $key.GetValue('Path', '', 'DoNotExpandEnvironmentNames'); Kind = $key.GetValueKind('Path') } } finally { $key.Close() }
}

$traces = [ordered]@{
  'a virtual machine' = {
    Settings 'vps\setup.iso', 'keys-vps\agent.conf'
    Machine vps "$settings\vps"
  }
  'a folder without a machine, on another drive' = {
    Settings @()
    Put "$settings\drive-vps-2" $env:SystemDrive[0]
    Own $otherHome
    Put "$otherHome\vps-2\disk.vhdx"
  }
  'the switch' = { New-VMSwitch -Name LAN -SwitchType Internal -Notes 'Made by VPS Control' | Out-Null }
  'the service, which runs' = {
    AgentFiles
    AgentService
    foreach ($group in $groups) {
      net.exe localgroup $group $account /add | Out-Null
      if ($LASTEXITCODE -ne 0) { throw "The service did not get into $group" }
    }
    AgentAsksHyperV
    Start-Service vps-agent
    # It has nothing to reach. But only a service that runs has a profile, and files that are in use.
    for ($try = 1; -not (Test-Path "$env:SystemRoot\ServiceProfiles\vps-agent"); $try++) {
      if ($try -ge 30) { throw 'Windows made no profile for the service' }
      Start-Sleep -Seconds 1
    }
    (Get-Service vps-agent).WaitForStatus('Running', '00:00:30')
  }
  'the command vps' = {
    New-Item -ItemType Directory -Force "$programs\bin" | Out-Null
    Copy-Item $Command "$programs\bin\vps.exe"
    $path = RawPath
    $end = if ($path.Value.EndsWith(';')) { ';' } else { '' }
    $key = [Microsoft.Win32.Registry]::LocalMachine.OpenSubKey($environment, $true)
    try { $key.SetValue('Path', $path.Value.TrimEnd(';') + ";$programs\bin$end", $path.Kind) } finally { $key.Close() }
  }
  'the updater' = { Service vps-updater "$programs\vps-setup.exe" 'service' }
  'VPS Connect, which runs' = {
    $file = Join-Path $env:RUNNER_TEMP 'key.conf'
    Put $file (Key)
    & $Connect connect $file 2>&1 | Out-Host # it is installed, and says that the VPS does not answer
    Remove-Item $file
    if (-not (Get-Process | Where-Object { $_.Path -eq "$env:APPDATA\VPS Control\vps-connect.exe" })) { throw 'VPS Connect does not run' }
    if (-not (Get-ItemProperty $run).'VPS Control') { throw 'VPS Connect does not start with Windows' }
    Value $approved 'VPS Control' ([byte[]](2, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0))
  }
  'rules of the firewall' = {
    foreach ($protocol in 'TCP', 'UDP') {
      New-NetFirewallRule -DisplayName vps-connect.exe -Direction Inbound -Action Allow -Protocol $protocol -Program "$env:APPDATA\VPS Control\vps-connect.exe" | Out-Null
    }
  }
  'the task' = { Register-ScheduledTask -TaskName 'VPS Setup' -Action (New-ScheduledTaskAction -Execute $Setup -Argument 'resume') | Out-Null }
  'files of setup' = { Settings 'ubuntu.img', 'host-key', 'tries.json', 'plan.json', 'hyperv.ps1', 'vps-setup.exe', 'seed-1\tunnel.json', 'agent-2\agent.conf' }
  'files for a moment' = {
    Put "$env:TEMP\vps-setup.exe", "$env:TEMP\vps-connect-1\windows.conf", "$env:TEMP\vps-control-1\setup.ps1", "$env:ProgramFiles\vps-control-1\vps-agent.exe"
  }
  'the cache of the launcher' = { Put "$env:LOCALAPPDATA\VPS Control\1.0.0\vps-setup-windows-amd64.exe" }
  'the entry in Apps' = {
    New-Item -ItemType Directory -Force $programs | Out-Null
    Copy-Item $Setup "$programs\vps-setup.exe"
    Value "$apps\VPS Control" DisplayName 'VPS Control'
    Settings @()
    # The sleep settings stay as they are after --yes. This shows that it can read the file.
    Put "$settings\computer.json" '{"hyperVWasOn":true,"powerScheme":"381b4222-f694-41f0-9685-ff5bb260df2e","sleepAfter":900,"hibernateAfter":0}'
  }
}

# Computer lists what this Windows has, one thing in each line. Same looks at the profile of the service by itself.
function Computer {
  Things | Where-Object { $_ -ne "task $profileTask" -and $_ -ne "file $($agentProfile[0])" -and $_ -notlike "registry *\$agentSid" }
}

function Things {
  $folders = "$env:SystemDrive\", $env:ProgramFiles, $env:ProgramData, "$env:SystemRoot\ServiceProfiles", $env:APPDATA, $env:LOCALAPPDATA
  $folders | ForEach-Object { Get-ChildItem -Force -LiteralPath $_ } | ForEach-Object { "file $($_.FullName)" }
  Get-ChildItem -Force "$env:TEMP\vps*" | ForEach-Object { "file $($_.FullName)" } # the rest comes and goes
  Get-ChildItem -Recurse -LiteralPath "$env:SystemDrive\VPS Control 2" | ForEach-Object { "file $($_.FullName)" }
  foreach ($folder in $settings, $otherHome) {
    if (Test-Path $folder) { Get-ChildItem -Force -Recurse -LiteralPath $folder | ForEach-Object { "file $($_.FullName)" } }
  }
  if (Test-Path $origins) { "registry $origins" }
  $path = RawPath
  "PATH $($path.Kind) $($path.Value)"
  # Defender brings itself up to date at any time, and its version is in the path.
  Get-CimInstance Win32_Service | ForEach-Object { "service $($_.Name) $($_.PathName -replace 'Windows Defender\\Platform\\[^\\]+', 'Windows Defender\Platform\*')" }
  Get-ScheduledTask -TaskPath '\' | ForEach-Object { "task $($_.TaskName)" }
  Get-ChildItem $apps, 'HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion\ProfileList' | ForEach-Object { "registry $($_.Name)" }
  foreach ($key in $run, $approved, $firewall, $origins) {
    if (Test-Path $key) { (Get-Item $key) | ForEach-Object { foreach ($name in $_.GetValueNames()) { "value $key $name $($_.GetValue($name))" } } }
  }
  foreach ($group in $groups) { net.exe localgroup $group | Where-Object { $_ -match '\\' } | ForEach-Object { "member of $group $_" } }
  Get-VM | ForEach-Object { "machine $($_.Name) $($_.Path)" }
  Get-VMSwitch | ForEach-Object { "switch $($_.Name)" }
  Get-Process | Where-Object { $_.Path -match 'vps' -and $_.Id -ne $PID } | ForEach-Object { "process $($_.Path)" }
}

# Same fails when something of ours is new, or anything at all is gone. Windows itself also adds things all the time.
function Same($before) {
  $now = @(Computer)
  # Nobody can delete a profile while Windows holds it. Then vps-setup leaves a task that does it when Windows starts.
  $left = @($agentProfile | Where-Object { Test-Path $_ })
  $task = Get-ScheduledTask | Where-Object { $_.TaskName -eq $profileTask }
  if ($left -and -not $task) { throw "Nothing is going to delete the profile of the service: $left" }
  if ($task -and -not $left) { throw "The task '$profileTask' has nothing to delete, and is still there" }
  if ($task) { Write-Host 'Windows still holds the profile of the service, and deletes it when it starts the next time' }
  $bad = @(Compare-Object $before $now | Where-Object { $_.SideIndicator -eq '<=' -or $_.InputObject -match 'vps|switch' })
  if ($bad) { throw "This is not as it was before:`n" + (($bad | ForEach-Object { "$($_.SideIndicator) $($_.InputObject)" }) -join "`n") }
}

# Foreign is about folders at our paths that somebody else has made. Setup says so, and changes nothing in them.
function Foreign([string[]]$folders, [int]$check, [int]$yes, $before) {
  $planted = @(Planted $folders)
  $says = $folders + 'perhaps somebody else has made it'
  Setup $check 'uninstall', '--check' -says $says
  Setup $yes 'uninstall', '--yes' -says $folders
  $bad = @(Compare-Object $planted @(Planted $folders))
  if ($bad) { throw "Setup has changed the folder of somebody else:`n" + ($bad | Out-String) }
  Get-VM | Where-Object { $_.Path -like "$otherHome\*" } | Remove-VM -Force
  for ($try = 1; ; $try++) { # Hyper-V lets go of a disk a moment after its machine is gone
    try { Remove-Item -Recurse -Force -LiteralPath $folders; break } catch { if ($try -ge 10) { throw } }
    Start-Sleep -Seconds 1
    $folders = @($folders | Where-Object { Test-Path -LiteralPath $_ })
    if (-not $folders) { break }
  }
  Same $before
}

function Planted([string[]]$folders) {
  foreach ($folder in $folders) {
    "$folder $((Get-Acl -LiteralPath $folder).Sddl)"
    foreach ($file in Get-ChildItem -Force -Recurse -File -LiteralPath $folder) {
      # Hyper-V has the files of its machines open, and nobody else can read them.
      if ($file.DirectoryName -match 'Virtual Machines') { $file.FullName } else { "$($file.FullName) $((Get-FileHash -LiteralPath $file.FullName).Hash)" }
    }
  }
  Get-VM | ForEach-Object { "$($_.Name) $($_.Path) $($_.State)" }
}

Say 'Things of others that look similar, and have to stay'
Machine 'other' "$env:SystemDrive\VPS Control 2\vps"
Put "$env:ProgramFiles\VPS Controller\x.exe"
New-NetFirewallRule -DisplayName 'VPS Controller' -Direction Inbound -Action Allow -Program "$env:ProgramFiles\VPS Controller\x.exe" | Out-Null
Value $run 'VPS Controller' 'x'

Say 'A look at a computer without VPS Control changes nothing'
$before = @(Computer)
Setup 0 'uninstall', '--check'
Setup 0 'uninstall', '--check'
Same $before

if ($Alone) {
  foreach ($name in $traces.Keys) {
    Say $name
    & $traces[$name]
    Setup 3 'uninstall', '--check'
    Setup 10 'uninstall', '--yes'
    Setup 0 'uninstall', '--check'
    Same $before
  }
} else {
  Say 'Everything together'
  foreach ($name in $traces.Keys) {
    Write-Host "  $name"
    & $traces[$name]
  }
  Setup 3 'uninstall', '--check'
  Setup 10 'uninstall', '--yes'
  Setup 0 'uninstall', '--check'
  Same $before

  Say 'Once more, with nothing there'
  Setup 10 'uninstall', '--yes'
  Same $before

  Say 'Folders of somebody else where ours would be'
  Put "$settings\notes.txt", "$settings\vps-setup.exe", "$otherHome\notes.txt"
  Put "$otherHome\origin" 'a guess'
  Foreign @($settings, $otherHome) 0 10 $before

  Say 'One of them next to things of ours'
  & $traces['files of setup']
  & $traces['the updater']
  Put "$otherHome\notes.txt"
  Foreign @($otherHome) 3 10 $before

  Say 'One of them with a virtual machine called vps'
  Machine vps "$otherHome\vps"
  Foreign @($otherHome) 3 1 $before

  Say 'From the list of apps, while another program uses a file'
  & $traces['files of setup']
  & $traces['the entry in Apps']
  $file = [IO.File]::Open("$settings\ubuntu.img", 'Open', 'Read', 'None')
  try { Setup 1 @('uninstall', '--yes') "$programs\vps-setup.exe" } finally { $file.Close() }
  if (-not (Test-Path "$apps\VPS Control")) { throw 'Nobody can try again, because the entry in Apps is gone' }
  Setup 10 @('uninstall', '--yes') "$programs\vps-setup.exe"
  Setup 0 'uninstall', '--check'
  # A program cannot delete itself, so Windows does that when it starts the next time.
  Remove-Item "$env:ProgramFiles\vps-setup-*.old"
  Same $before

  Say 'With the command vps, which runs until everything is gone'
  & $traces['the entry in Apps']
  & $traces['the command vps']
  Push-Location $env:TEMP # which program it starts must not depend on this
  try {
    Setup 0 @('version') "$programs\bin\vps.exe"
    Setup 3 @('uninstall', '--check') "$programs\bin\vps.exe" -says "$programs\bin in the PATH of Windows"
    Setup 2 @('no-such-command') "$programs\bin\vps.exe"
    Setup 10 @('uninstall', '--yes') "$programs\bin\vps.exe"
  } finally { Pop-Location }
  Setup 0 'uninstall', '--check'
  Remove-Item "$env:ProgramFiles\vps-setup-*.old"
  Same $before
}
Say 'All of it works'
exit 0
