# A stand-in for Hyper-V's commands. The machine is a JSON file, and every change is written to a log.
# It refuses what the real commands refuse.
$file = $env:FAKE_VM
$text = New-Object Text.UTF8Encoding $false # Windows PowerShell 5.1 would write something else
function Write-Call($line) { [IO.File]::AppendAllText("$file.log", "$line`n", $text) }
function Read-Vm { [IO.File]::ReadAllText($file, $text) | ConvertFrom-Json }
function Save-Vm($vm) { [IO.File]::WriteAllText($file, ($vm | ConvertTo-Json), $text) }

function Get-VM { param($Id) Read-Vm; if (-not $Id) { [pscustomobject]@{ Name = 'other'; Id = 2; State = 'Running' } } }
function Get-VMHost { [pscustomobject]@{ LogicalProcessorCount = 20; MemoryCapacity = 32GB } }
function Stop-VM { param($VM, [switch]$Force)
  if ($VM.Id -ne 1) { throw 'wrong machine' }
  if ($VM.StopFails -eq 'on') { throw 'the guest does not answer' }
  $vm = Read-Vm; $vm.State = 'Off'; Save-Vm $vm; Write-Call 'stop'
  if ($vm.StopFails -eq 'off') { throw 'lost the connection to the guest' }
}
function Start-VM { param($VM)
  $vm = Read-Vm
  if ($vm.State -ne 'Off') { throw 'must be off' }
  if ($vm.StartFailures -gt 0) { $vm.StartFailures--; Save-Vm $vm; throw 'busy' }
  if ($vm.MemoryStartup -gt $vm.HostFree) { throw 'not enough memory' }
  $vm.State = 'Running'; $vm.MemoryAssigned = $vm.MemoryStartup; Save-Vm $vm; Write-Call 'start'
}
function Set-VMProcessor { param($VM, $Count, $ExposeVirtualizationExtensions)
  $vm = Read-Vm
  if ($vm.State -ne 'Off') { throw 'must be off' }
  if ($Count -gt 20) { throw 'too many processors' }
  $vm.ProcessorCount = $Count; Save-Vm $vm; Write-Call "cpu $Count nested $ExposeVirtualizationExtensions"
}
function Set-VMMemory { param($VM, $DynamicMemoryEnabled, [int64]$MinimumBytes, [int64]$StartupBytes, [int64]$MaximumBytes, $Buffer)
  $vm = Read-Vm
  if ($vm.State -ne 'Off') {
    if (-not $vm.DynamicMemoryEnabled -or $StartupBytes -or $MinimumBytes -gt $vm.MemoryMinimum -or $MaximumBytes -lt $vm.MemoryMaximum) { throw 'must be off' }
  } else { $vm.DynamicMemoryEnabled = $DynamicMemoryEnabled; $vm.MemoryStartup = $StartupBytes }
  if ($vm.DynamicMemoryEnabled) {
    if ($MinimumBytes -gt $vm.MemoryStartup -or $vm.MemoryStartup -gt $MaximumBytes) { throw 'not a range' }
    $vm.MemoryMinimum = $MinimumBytes; $vm.MemoryMaximum = $MaximumBytes
  }
  Save-Vm $vm
  Write-Call "memory $($MinimumBytes/1GB) $($StartupBytes/1GB) $($MaximumBytes/1GB)"
}
function Set-VM { param($VM, $AutomaticStartAction) Write-Call "autostart $AutomaticStartAction" }
function Start-Sleep { param($Seconds) }

function Get-VMNetworkAdapter { param($VM) [pscustomobject]@{ SwitchName = (Read-Vm).Switch } }
function Get-VMSwitch { [pscustomobject]@{ Name = 'Default Switch'; SwitchType = 'Internal' }; (Read-Vm).Switches; if ((Read-Vm).HasLan) { [pscustomobject]@{ Name = 'LAN'; SwitchType = 'External' } } }
function Get-NetAdapter { param([switch]$Physical)
  if ((Read-Vm).Adapters) { return (Read-Vm).Adapters }
  [pscustomobject]@{ Name = 'Wi-Fi'; Status = 'Up'; MediaType = 'Native 802.11' }
  foreach ($status in (Read-Vm).Cables) { [pscustomobject]@{ Name = 'Ethernet'; Status = $status; MediaType = '802.3' } }
}
function New-VMSwitch { param($Name, $Notes, $NetAdapterName, $AllowManagementOS)
  $vm = Read-Vm; $vm.HasLan = $true; Save-Vm $vm; Write-Call "new switch $Name on $NetAdapterName shared $AllowManagementOS note $Notes"
  [pscustomobject]@{ Name = $Name; SwitchType = 'External' }
}
function Connect-VMNetworkAdapter { param($VMNetworkAdapter, $SwitchName)
  $vm = Read-Vm
  if ($vm.ConnectFails) { throw 'cannot connect' }
  $vm.Switch = $SwitchName; Save-Vm $vm; Write-Call "connect $SwitchName"
}
