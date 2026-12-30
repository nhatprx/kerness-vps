# Stand-ins that write down how they were called. The machines are in the file FAKE_VMS, with a line for each: name, MAC, state, path.
# FAKE_FAIL names a command that fails, the first FAKE_FAILURES times.
# Keep this file ASCII-only: Windows PowerShell 5.1 misreads UTF-8 without a BOM.
$text = New-Object Text.UTF8Encoding $false # Windows PowerShell 5.1 would write something else
$failures = [int]$env:FAKE_FAILURES
# The error is one that -ErrorAction can hide, like those of most commands.
function Use-Fake($Name) { if ($Name -eq $env:FAKE_FAIL -and $script:failures-- -gt 0) { Write-Error "broken: $Name" } }
function Note { param($Line) [IO.File]::AppendAllText($env:FAKE_CALLS, "$Line`n", $text) }
# FAKE_CABLED names a machine at the switch LAN.
# With FAKE_REMEMBERS, what a call has removed is gone afterwards.
function Test-Gone($Line) { $env:FAKE_REMEMBERS -and [IO.File]::Exists($env:FAKE_CALLS) -and [IO.File]::ReadAllLines($env:FAKE_CALLS) -contains $Line }

function Get-VM {
  Use-Fake 'Get-VM'
  [IO.File]::ReadAllLines($env:FAKE_VMS, $text) | Where-Object { $_ } | ForEach-Object {
    $n, $m, $s, $p = $_ -split ' ', 4
    [pscustomobject]@{ Id = "id-$m"; Name = $n; MacAddress = $m; State = $s; Path = $p; ProcessorCount = 4; MemoryAssigned = [int64]2GB; AutomaticStartAction = "$env:FAKE_AUTOSTART" }
  }
}
function Save-Vms($machines) { [IO.File]::WriteAllLines($env:FAKE_VMS, [string[]]@($machines | ForEach-Object { "$($_.Name) $($_.MacAddress) $($_.State) $($_.Path)" }), $text) }
function Convert-VHD { param($Path, $DestinationPath, $VHDType) Note "convert $Path $VHDType"; Use-Fake 'Convert-VHD' }
function Resize-VHD { param($Path, $SizeBytes) Note "resize $($SizeBytes / 1GB)"; Use-Fake 'Resize-VHD' }
function Get-VMSwitch { param($Id) [pscustomobject]@{ Name = 'Standardswitch'; Notes = '' }; if (-not $Id) { if (-not (Test-Gone 'remove switch LAN')) { [pscustomobject]@{ Name = 'LAN'; Notes = 'Made by VPS Control' } }; [pscustomobject]@{ Name = 'Mine'; Notes = ''; SwitchType = $env:FAKE_SWITCH }; if ($env:FAKE_OLD) { [pscustomobject]@{ Name = 'LAN'; Notes = ''; SwitchType = $env:FAKE_OLD } } } }
function Remove-VMSwitch { param([Parameter(ValueFromPipeline)]$VMSwitch, [switch]$Force) process { Note "remove switch $($VMSwitch.Name)"; Use-Fake 'Remove-VMSwitch'; $script:offline = [int]$env:FAKE_OFFLINE } }
# FAKE_SWITCH is the kind of the switch Mine, and FAKE_OLD that of a switch LAN without a note.
$offline = 0 # how often there is no route after the switch has gone
function Get-NetRoute { [CmdletBinding()] param($DestinationPrefix) if ($script:offline-- -gt 0) { Write-Error 'no route' } else { "route to $DestinationPrefix" } }
function New-VM { param($Name, $Generation, $Path, $VHDPath, $MemoryStartupBytes, $SwitchName)
  Note "new $Name generation $Generation memory $($MemoryStartupBytes / 1GB) on $SwitchName"
  Use-Fake 'New-VM'
  $vm = [pscustomobject]@{ Id = 'id-000000000000'; Name = $Name; MacAddress = '000000000000'; State = 'Off'; Path = "$Path\$Name" }
  Save-Vms (@(Get-VM) + $vm)
  $vm
}
function Set-VMProcessor { param($VM, $Count) Note "cpu $Count"; Use-Fake 'Set-VMProcessor' }
function Set-VMMemory { param($VM, $DynamicMemoryEnabled, $MinimumBytes, $MaximumBytes, $Buffer) Note "memory $($MinimumBytes / 1GB) to $($MaximumBytes / 1GB)"; Use-Fake 'Set-VMMemory' }
function Set-VM { param($VM, $AutomaticStartAction, $AutomaticStopAction, $CheckpointType) Note "set $AutomaticStartAction $AutomaticStopAction $CheckpointType"; Use-Fake 'Set-VM' }
function Set-VMFirmware { param($VM, $EnableSecureBoot, $SecureBootTemplate, $FirstBootDevice) Note "firmware $EnableSecureBoot $SecureBootTemplate $FirstBootDevice"; Use-Fake 'Set-VMFirmware' }
function Get-VMNetworkAdapter { param([Parameter(ValueFromPipeline)]$VM) process { [pscustomobject]@{ MacAddress = $VM.MacAddress; SwitchName = $(if ($VM.Name -eq $env:FAKE_CABLED) { 'LAN' } else { $VM.Path }) } } }
function Set-VMNetworkAdapter { param($VMNetworkAdapter, $StaticMacAddress) Note "mac $StaticMacAddress"; Use-Fake 'Set-VMNetworkAdapter' }
function Add-VMDvdDrive { param($VM, $Path) Note "cd $Path"; Use-Fake 'Add-VMDvdDrive' }
function Get-VMDvdDrive { param($VM) "the CD of $($VM.Name)" }
function Remove-VMDvdDrive { param([Parameter(ValueFromPipeline)]$VMDvdDrive) process { Note "eject $VMDvdDrive"; Use-Fake 'Remove-VMDvdDrive' } }
# FAKE_DISK gives one machine a disk somewhere: its name and the path.
function Get-VMHardDiskDrive { param($VM)
  $name, $path = "$env:FAKE_DISK" -split ' ', 2
  if ($name -and $name -eq $VM.Name) { [pscustomobject]@{ Path = $path } } else { 'the-disk' }
}
function Set-VMComPort { param($VM, $Number, $Path) Note "com$Number $Path"; Use-Fake 'Set-VMComPort' }
function Start-VM { param($VM) Note "start $($VM.Name)"; Use-Fake 'Start-VM' }
function Stop-VM { param($VM, [switch]$TurnOff, [switch]$Force)
  if ($VM.State -in 'Off', 'Saved') { throw 'not in this state' }
  Note "$(if ($TurnOff) { 'off' } else { 'stop' }) $($VM.Name)"; Use-Fake 'Stop-VM'
  $VM.State = 'Off'
}
function Remove-VM { param($VM, [switch]$Force)
  if ($VM.State -notin 'Off', 'Saved') { throw 'not in this state' }
  Note "remove $($VM.Name)"; Use-Fake 'Remove-VM'
  Save-Vms (Get-VM | Where-Object { $_.Id -ne $VM.Id })
}
# FAKE_RANDOM has the numbers that come one after the other.
$random = "$env:FAKE_RANDOM" -split ' '
$nth = 0
function Get-Random { param($Minimum, $Maximum) if (-not $random[$script:nth]) { throw 'no more random numbers' }; [int]$random[$script:nth++] }
function Start-Sleep { param($Seconds) Note "sleep $Seconds" }

# C is on an SSD, D on a hard disk, E a USB disk, F a disk made by Windows out of others, G a card reader, and H is locked.
function Get-Volume {
  foreach ($line in 'C Windows Fixed NTFS 100 500', 'D Data Fixed NTFS 900 1000', 'E Stick Fixed NTFS 50 60', 'F Pool Fixed ReFS 70 80', 'G Card Removable NTFS 10 20', 'H Secret Fixed  0 0') {
    $letter, $label, $type, $system, $free, $size = $line -split ' '
    $label = $label -replace 'Data', "D$([char]0x1EEF) li$([char]0x1EC7)u"
    [pscustomobject]@{ DriveLetter = [char]$letter; FileSystemLabel = $label; DriveType = $type; FileSystem = $system; SizeRemaining = [int64]$free; Size = [int64]$size }
  }
}
function Get-Partition { [CmdletBinding()] param([char]$DriveLetter) if ($DriveLetter -eq 'F') { Write-Error 'none' } else { [pscustomobject]@{ DiskNumber = [uint32]('CDE'.IndexOf($DriveLetter)) } } }
function Get-PhysicalDisk { foreach ($disk in '0 NVMe SSD', '1 SATA HDD', '2 USB Unspecified') { $id, $bus, $kind = $disk -split ' '; [pscustomobject]@{ DeviceId = $id; BusType = $bus; MediaType = $kind } } }

# What kind of PC this is comes from FAKE_PC, as JSON.
function Get-Pc { $env:FAKE_PC | ConvertFrom-Json }
function Get-CimInstance { param($ClassName)
  $pc = Get-Pc
  if ($ClassName -eq 'Win32_Processor') { return 1, 2 | ForEach-Object { [pscustomobject]@{ VirtualizationFirmwareEnabled = $pc.firmware; Architecture = [uint16]$(if ($pc.arm) { 12 } else { 9 }) } } }
  $user = $pc.user -replace 'ME', [Security.Principal.WindowsIdentity]::GetCurrent().Name
  [pscustomobject]@{ TotalPhysicalMemory = [uint64]34359738368; NumberOfLogicalProcessors = [uint32]20; HypervisorPresent = $pc.hypervisor; UserName = $user }
}
function Get-WindowsOptionalFeature { [CmdletBinding()] param([switch]$Online, $FeatureName)
  $state = (Get-Pc).feature
  if ($state) { [pscustomobject]@{ FeatureName = $FeatureName; State = $state } } else { Write-Error 'no such feature' }
}
function Enable-WindowsOptionalFeature { [CmdletBinding()] param([switch]$Online, $FeatureName, [switch]$All, [switch]$NoRestart)
  Note "enable $FeatureName all $All, without restart $NoRestart"; Use-Fake 'Enable-WindowsOptionalFeature'
  [pscustomobject]@{ Online = $true; RestartNeeded = $true }
}
function Disable-WindowsOptionalFeature { [CmdletBinding()] param([switch]$Online, $FeatureName, [switch]$NoRestart)
  Note "disable $FeatureName, without restart $NoRestart"; Use-Fake 'Disable-WindowsOptionalFeature'
  [pscustomobject]@{ Online = $true; RestartNeeded = $true }
}
function Get-Service { [CmdletBinding()] param($Name) if ((Get-Pc).service) { [pscustomobject]@{ Name = $Name } } else { Write-Error 'no such service' } }
function Get-ItemProperty { param($Path) [pscustomobject]@{ EditionID = (Get-Pc).edition } }
function Get-NetAdapter { param([switch]$Physical)
  foreach ($line in 'Up 802.3', 'Disconnected 802.3', 'Up Native 802.11') { $status, $type = $line -split ' ', 2; [pscustomobject]@{ Name = "Cable $status"; Status = $status; MediaType = $type } }
}

# The rules of the firewall are in FAKE_RULES: one program for each, with ; between them.
function Get-NetFirewallApplicationFilter { foreach ($program in 'Any', '', 'C:\Windows\System32\svchost.exe' + "$env:FAKE_RULES" -split ';') { if (-not (Test-Gone "remove rule for $program")) { [pscustomobject]@{ Program = $program } } } }
function Get-NetFirewallRule { param([Parameter(ValueFromPipeline)]$AssociatedNetFirewallApplicationFilter) process { [pscustomobject]@{ Rule = "for $($AssociatedNetFirewallApplicationFilter.Program)" } } }
function Remove-NetFirewallRule { param([Parameter(ValueFromPipeline)]$InputObject) process { Note "remove rule $($InputObject.Rule)"; Use-Fake 'Remove-NetFirewallRule' } }

function New-ScheduledTaskAction { param($Execute, $Argument) "$Execute $Argument" }
function New-ScheduledTaskTrigger { param([switch]$AtLogOn, $User) "logon $AtLogOn of $User" }
function New-ScheduledTaskPrincipal { param($UserId, $LogonType, $RunLevel) "$UserId $LogonType $RunLevel" }
function New-ScheduledTaskSettingsSet { param([switch]$AllowStartIfOnBatteries, [switch]$DontStopIfGoingOnBatteries, $ExecutionTimeLimit) "limit $ExecutionTimeLimit" }
function Register-ScheduledTask { param($TaskName, [switch]$Force, $Action, $Trigger, $Principal, $Settings)
  Note "register $TaskName, replace $Force, run $Action, at $Trigger, as $Principal, $Settings"; Use-Fake 'Register-ScheduledTask'
  'a task, which must not get into the answer'
}
function Get-ScheduledTask { [CmdletBinding()] param($TaskName) if ($env:FAKE_TASK -and -not (Test-Gone 'unregister task VPS Setup')) { "task $TaskName" } else { Write-Error 'no such task' } }
function Unregister-ScheduledTask { [CmdletBinding(SupportsShouldProcess)] param([Parameter(ValueFromPipeline)]$InputObject, $TaskName)
  process { if ($env:FAKE_TASK) { Note "unregister $InputObject$TaskName"; Use-Fake 'Unregister-ScheduledTask' } else { Write-Error 'no such task' } }
}
function powercfg.exe { Note "powercfg $args"; $global:LASTEXITCODE = 0; if ("powercfg $args" -eq $env:FAKE_FAIL) { $global:LASTEXITCODE = 1; 'not a part of the answer' } }
