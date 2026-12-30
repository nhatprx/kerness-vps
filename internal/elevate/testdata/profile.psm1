# Stands for the parts of Windows that the task for a profile uses. FAKE_PROFILE says what is special.
function Write-Call($text) { [IO.File]::AppendAllText($env:FAKE_LOG, "$text`n") }
$script:tries = 0

function Test-Path($Path, $LiteralPath) {
  if ($LiteralPath) { return [IO.Directory]::Exists($LiteralPath) }
  if ($Path -ne 'HKLM:\SYSTEM\CurrentControlSet\Services\vps-control-test') { throw "looked at $Path" }
  $env:FAKE_PROFILE -eq 'installed'
}

function Get-WmiObject($Class, $Filter) {
  if ($Class -ne 'Win32_UserProfile') { throw "asked for $Class" }
  Write-Call "ask $Filter"
  $profile = New-Object psobject
  $profile | Add-Member ScriptMethod Delete {
    Write-Call 'delete profile'
    $script:tries++
    if ($env:FAKE_PROFILE -eq 'stuck' -or ($env:FAKE_PROFILE -eq 'busy' -and $script:tries -lt 3)) { throw 'in use' }
  }
  $profile
}

function Start-Sleep($Seconds) { Write-Call "wait $Seconds" }
function schtasks.exe { Write-Call "schtasks $args" }

Export-ModuleMember -Function Test-Path, Get-WmiObject, Start-Sleep, schtasks.exe
