#Requires -RunAsAdministrator
# Runs the dashboard at boot, without anyone signed in, as an ordinary (non-elevated) user.
# ASCII-only on purpose, see server/hyperv-worker.ps1.
param([string]$User = "$env:USERDOMAIN\$env:USERNAME", [switch]$Uninstall)
$ErrorActionPreference = 'Stop'
$name = 'VPS Control'
if ($Uninstall) {
  Stop-ScheduledTask -TaskName $name -ErrorAction SilentlyContinue
  Unregister-ScheduledTask -TaskName $name -Confirm:$false
  Write-Host "Removed task '$name'."
  return
}
$root = Split-Path $PSScriptRoot -Parent
if (-not (Test-Path "$root\data\config.json")) { throw 'Run "npm run setup" first.' }
if (-not (Test-Path "$root\web\dist\index.html")) { throw 'Run "npm run build" first.' }
$node = (Get-Command node.exe).Source

# S-1-5-32-578 = Hyper-V Administrators (the display name is localized)
$sid = (New-Object Security.Principal.NTAccount($User)).Translate([Security.Principal.SecurityIdentifier])
if (-not (Get-LocalGroupMember -SID 'S-1-5-32-578' | Where-Object { $_.SID -eq $sid })) {
  Add-LocalGroupMember -SID 'S-1-5-32-578' -Member $sid
  Write-Host "Added $User to Hyper-V Administrators."
}
$action = New-ScheduledTaskAction -Execute $node -Argument 'server\main.ts' -WorkingDirectory $root
$trigger = New-ScheduledTaskTrigger -AtStartup
$principal = New-ScheduledTaskPrincipal -UserId $User -LogonType S4U -RunLevel Limited
$settings = New-ScheduledTaskSettingsSet -ExecutionTimeLimit ([TimeSpan]::Zero) -RestartCount 999 -RestartInterval (New-TimeSpan -Minutes 1) -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -MultipleInstances IgnoreNew
Register-ScheduledTask -TaskName $name -Action $action -Trigger $trigger -Principal $principal -Settings $settings -Force | Out-Null
Start-ScheduledTask -TaskName $name
Write-Host "Task '$name' is running. Open http://localhost:8787"
