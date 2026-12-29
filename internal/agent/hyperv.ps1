# Runs one action for the VPS agent and prints one JSON answer. The request comes in as data, never as code.
# Keep this file ASCII-only: Windows PowerShell 5.1 misreads UTF-8 without a BOM.
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
$WarningPreference = 'SilentlyContinue' # warnings would end up in the answer
# Only Windows' own modules, because others can write to the user's folder of modules.
if ($PSVersionTable.PSEdition -eq 'Desktop') { $env:PSModulePath = "$PSHOME\Modules" }
[Console]::OutputEncoding = New-Object System.Text.UTF8Encoding($false)

function Get-TargetVm {
  # Exact match on purpose: Get-VM -Name treats * and ? as wildcards.
  $found = @(Get-VM | Where-Object { $_.Name -eq $request.vmName })
  if ($found.Count -ne 1) { throw "there must be exactly one virtual machine named '$($request.vmName)', found $($found.Count)" }
  $found[0]
}

function Get-Status($vm) {
  $machine = Get-VMHost
  # A fixed amount of memory is a range of one value.
  $min = $vm.MemoryStartup; $max = $vm.MemoryStartup
  if ($vm.DynamicMemoryEnabled) { $min = $vm.MemoryMinimum; $max = $vm.MemoryMaximum }
  @{
    vmName = $vm.Name; state = $vm.State.ToString(); cpu = $vm.ProcessorCount; dynamicMemory = $vm.DynamicMemoryEnabled
    minGB = $min / 1GB; maxGB = $max / 1GB; memoryAssigned = $vm.MemoryAssigned
    hostCPU = $machine.LogicalProcessorCount; hostMemory = $machine.MemoryCapacity
  }
}

function Set-Share($vm) {
  $min = [int64]$request.minGB * 1GB
  $max = [int64]$request.maxGB * 1GB
  if ($vm.State -ne 'Off') {
    Set-VMMemory -VM $vm -MinimumBytes $min -MaximumBytes $max
    return
  }
  # While a guest may run virtual machines of its own, Hyper-V does not take memory back from it.
  Set-VMProcessor -VM $vm -Count $request.cpu -ExposeVirtualizationExtensions $false
  Set-VMMemory -VM $vm -DynamicMemoryEnabled $true -MinimumBytes $min -StartupBytes ([int64]$request.startupGB * 1GB) -MaximumBytes $max -Buffer 20
  Set-VM -VM $vm -AutomaticStartAction Start
}

function Get-Switch($vm) { @(Get-VMNetworkAdapter -VM $vm)[0].SwitchName }

# Puts the machine on the home network, next to the other computers, and returns the name of the switch it was on,
# or nothing when it is there already.
function Join-HomeNetwork($vm) {
  $before = Get-Switch $vm
  $outside = @(Get-VMSwitch | Where-Object { $_.SwitchType -eq 'External' })
  if ($before -and $outside.Name -contains $before) { return '' }
  if ($outside.Count -eq 0) {
    # Wi-Fi is left out: many access points drop the traffic of a second computer behind one adapter.
    $wired = @(Get-NetAdapter -Physical | Where-Object { $_.Status -eq 'Up' -and $_.MediaType -eq '802.3' })
    if ($wired.Count -ne 1) { throw "expected one connected network cable, found $($wired.Count)" }
    # setup.ps1 knows by the note that it may remove this one again.
    $outside = @(New-VMSwitch -Name 'LAN' -Notes 'Made by VPS Control' -NetAdapterName $wired[0].Name -AllowManagementOS $true)
  }
  # One without a cable would leave the machine without a network, so it only counts when there is nothing better.
  $up = @(Get-NetAdapter | Where-Object { $_.Status -eq 'Up' }).InterfaceDescription
  $best = @($outside | Where-Object { $up -contains $_.NetAdapterInterfaceDescription }) + $outside
  Connect-VMNetworkAdapter -VMNetworkAdapter @(Get-VMNetworkAdapter -VM $vm)[0] -SwitchName $best[0].Name
  $before
}

function Start-Again($id) {
  for ($try = 1; (Get-VM -Id $id).State -eq 'Off'; $try++) {
    try { Start-VM -VM (Get-VM -Id $id) } catch { if ($try -ge 5) { throw } }
    Start-Sleep -Seconds 3
  }
}

function Set-ShareWithRestart($vm) {
  # Written down now, because $vm follows the machine.
  $id = $vm.Id
  $cpu = $vm.ProcessorCount
  $memory = @{ DynamicMemoryEnabled = $vm.DynamicMemoryEnabled; StartupBytes = $vm.MemoryStartup }
  if ($vm.DynamicMemoryEnabled) { $memory.MinimumBytes = $vm.MemoryMinimum; $memory.MaximumBytes = $vm.MemoryMaximum }
  try {
    # The guest shuts down cleanly. -Force only skips the prompt, and cuts power if the guest takes over 5 minutes.
    Stop-VM -VM $vm -Force
    Set-Share (Get-VM -Id $id)
    Start-Again $id
  } catch {
    $problem = $_
    $vm = Get-VM -Id $id
    if ($vm.State -eq 'Off') {
      # Nobody can start it from the dashboard now, so it comes back with the share that it could start with before.
      try {
        Set-VMProcessor -VM $vm -Count $cpu
        Set-VMMemory -VM $vm @memory
      } finally { Start-Again $id }
    }
    throw $problem
  }
}

try {
  $request = $env:VPS_AGENT_REQUEST | ConvertFrom-Json
  $result = $null
  switch -CaseSensitive ($request.action) {
    'list' { $result = @(Get-VM | ForEach-Object { $_.Name }) }
    'status' { $result = Get-Status (Get-TargetVm) }
    'join' { $result = Join-HomeNetwork (Get-TargetVm) }
    'switch' { Connect-VMNetworkAdapter -VMNetworkAdapter @(Get-VMNetworkAdapter -VM (Get-TargetVm))[0] -SwitchName $request.switch }
    'configure' {
      $vm = Get-TargetVm
      if ($request.restart) { Set-ShareWithRestart $vm } else { Set-Share $vm }
    }
    default { throw 'unknown action' }
  }
  $answer = @{ result = $result }
} catch {
  $answer = @{ error = $_.Exception.Message }
}
ConvertTo-Json -InputObject $answer -Depth 4 -Compress
