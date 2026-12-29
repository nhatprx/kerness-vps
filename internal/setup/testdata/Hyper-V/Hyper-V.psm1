# Stand-ins that write down how they were called. The machines are in the file FAKE_VMS, one name and MAC per line.
function Note { param($Line) Add-Content -Path $env:FAKE_CALLS -Value $Line }
function Get-VM { Get-Content $env:FAKE_VMS | Where-Object { $_ } | ForEach-Object { $n, $m, $p = $_ -split ' ', 3; [pscustomobject]@{ Name = $n; MacAddress = $m; Path = $p; State = 'Running' } } }
function Convert-VHD { param($Path, $DestinationPath, $VHDType) Note "convert $Path $VHDType" }
function Resize-VHD { param($Path, $SizeBytes) Note "resize $($SizeBytes / 1GB)" }
function Get-VMSwitch { param($Id) [pscustomobject]@{ Name = 'Standardswitch'; Notes = '' }; if (-not $Id) { [pscustomobject]@{ Name = 'LAN'; Notes = 'Made by VPS Control' }; [pscustomobject]@{ Name = 'Mine'; Notes = ''; SwitchType = $env:FAKE_SWITCH } } }
function Remove-VMSwitch { param([Parameter(ValueFromPipeline)]$VMSwitch, [switch]$Force) process { Note "remove switch $($VMSwitch.Name)" } }
function New-VM { param($Name, $Generation, $Path, $VHDPath, $MemoryStartupBytes, $SwitchName)
  Note "new $Name generation $Generation memory $($MemoryStartupBytes / 1GB) on $SwitchName"
  [pscustomobject]@{ Name = $Name; MacAddress = '' }
}
function Set-VMProcessor { param($VM, $Count) Note "cpu $Count" }
function Set-VMMemory { param($VM, $DynamicMemoryEnabled, $MinimumBytes, $MaximumBytes, $Buffer) Note "memory $($MinimumBytes / 1GB) to $($MaximumBytes / 1GB)" }
function Set-VM { param($VM, $AutomaticStartAction, $AutomaticStopAction, $CheckpointType) Note "set $AutomaticStartAction $AutomaticStopAction $CheckpointType" }
function Set-VMFirmware { param($VM, $EnableSecureBoot, $SecureBootTemplate, $FirstBootDevice) Note "firmware $EnableSecureBoot $SecureBootTemplate $FirstBootDevice" }
function Get-VMNetworkAdapter { param([Parameter(ValueFromPipeline)]$VM) process { [pscustomobject]@{ MacAddress = $VM.MacAddress; SwitchName = $VM.Path } } }
function Set-VMNetworkAdapter { param($VMNetworkAdapter, $StaticMacAddress) Note "mac $StaticMacAddress" }
function Add-VMDvdDrive { param($VM, $Path) Note "cd $Path" }
function Get-VMHardDiskDrive { param($VM) 'the-disk' }
function Set-VMComPort { param($VM, $Number, $Path) Note "com$Number $Path" }
function Stop-VM { param($VM, [switch]$TurnOff, [switch]$Force) Note "off $($VM.Name)" }
# C is on an SSD, D on a hard disk, E a USB disk, F a disk made by Windows out of others, G a card reader, and H is locked.
function Get-Volume {
  foreach ($line in 'C Windows Fixed NTFS 100 500', 'D Data Fixed NTFS 900 1000', 'E Stick Fixed NTFS 50 60', 'F Pool Fixed ReFS 70 80', 'G Card Removable NTFS 10 20', 'H Secret Fixed  0 0') {
    $letter, $label, $type, $system, $free, $size = $line -split ' '
    [pscustomobject]@{ DriveLetter = [char]$letter; FileSystemLabel = $label; DriveType = $type; FileSystem = $system; SizeRemaining = [int64]$free; Size = [int64]$size }
  }
}
function Get-Partition { [CmdletBinding()] param([char]$DriveLetter) if ($DriveLetter -eq 'F') { Write-Error 'none' } else { [pscustomobject]@{ DiskNumber = [uint32]('CDE'.IndexOf($DriveLetter)) } } }
function Get-PhysicalDisk { foreach ($disk in '0 NVMe SSD', '1 SATA HDD', '2 USB Unspecified') { $id, $bus, $kind = $disk -split ' '; [pscustomobject]@{ DeviceId = $id; BusType = $bus; MediaType = $kind } } }
function Remove-VM { param($VM, [switch]$Force) Note "remove $($VM.Name)" }
