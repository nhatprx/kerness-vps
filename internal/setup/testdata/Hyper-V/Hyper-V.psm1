# Stand-ins that write down how they were called. The machines are in the file FAKE_VMS, one name and MAC per line.
function Note { param($Line) Add-Content -Path $env:FAKE_CALLS -Value $Line }
function Get-VM { Get-Content $env:FAKE_VMS | Where-Object { $_ } | ForEach-Object { $n, $m, $p = $_ -split ' ', 3; [pscustomobject]@{ Name = $n; MacAddress = $m; Path = $p; State = 'Running' } } }
function Convert-VHD { param($Path, $DestinationPath, $VHDType) Note "convert $Path $VHDType" }
function Resize-VHD { param($Path, $SizeBytes) Note "resize $($SizeBytes / 1GB)" }
function Get-VMSwitch { param($Id) [pscustomobject]@{ Name = 'Standardswitch' } }
function New-VM { param($Name, $Generation, $Path, $VHDPath, $MemoryStartupBytes, $SwitchName)
  Note "new $Name generation $Generation memory $($MemoryStartupBytes / 1GB) on $SwitchName"
  [pscustomobject]@{ Name = $Name; MacAddress = '' }
}
function Set-VMProcessor { param($VM, $Count) Note "cpu $Count" }
function Set-VMMemory { param($VM, $DynamicMemoryEnabled, $MinimumBytes, $MaximumBytes, $Buffer) Note "memory $($MinimumBytes / 1GB) to $($MaximumBytes / 1GB)" }
function Set-VM { param($VM, $AutomaticStartAction, $AutomaticStopAction, $CheckpointType) Note "set $AutomaticStartAction $AutomaticStopAction $CheckpointType" }
function Set-VMFirmware { param($VM, $EnableSecureBoot, $SecureBootTemplate, $FirstBootDevice) Note "firmware $EnableSecureBoot $SecureBootTemplate $FirstBootDevice" }
function Get-VMNetworkAdapter { param([Parameter(ValueFromPipeline)]$VM) process { [pscustomobject]@{ MacAddress = $VM.MacAddress } } }
function Set-VMNetworkAdapter { param($VMNetworkAdapter, $StaticMacAddress) Note "mac $StaticMacAddress" }
function Add-VMDvdDrive { param($VM, $Path) Note "cd $Path" }
function Get-VMHardDiskDrive { param($VM) 'the-disk' }
function Set-VMComPort { param($VM, $Number, $Path) Note "com$Number $Path" }
function Stop-VM { param($VM, [switch]$TurnOff, [switch]$Force) Note "off $($VM.Name)" }
function Remove-VM { param($VM, [switch]$Force) Note "remove $($VM.Name)" }
