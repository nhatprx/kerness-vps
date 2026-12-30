# Runs one action for the installer and prints one JSON answer. The request comes in as data, never as code.
# Keep this file ASCII-only: Windows PowerShell 5.1 misreads UTF-8 without a BOM.
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
$WarningPreference = 'SilentlyContinue' # warnings would end up in the answer
# Only Windows' own modules, because others can write to the user's folder of modules.
if ($PSVersionTable.PSEdition -eq 'Desktop') { $env:PSModulePath = "$PSHOME\Modules" }
[Console]::OutputEncoding = New-Object System.Text.UTF8Encoding($false)

$feature = 'Microsoft-Hyper-V-All'
$task = 'VPS Setup'

function Get-Facts {
  $system = Get-CimInstance Win32_ComputerSystem
  $cpu = @(Get-CimInstance Win32_Processor)[0]
  # Windows Home does not know the feature at all.
  $state = Get-WindowsOptionalFeature -Online -FeatureName $feature -ErrorAction SilentlyContinue
  $enabled = [bool]($state -and $state.State.ToString() -eq 'Enabled' -and (Get-Service vmms -ErrorAction SilentlyContinue))
  @{
    edition = (Get-ItemProperty 'HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion').EditionID
    memory = $system.TotalPhysicalMemory
    threads = $system.NumberOfLogicalProcessors
    arm = $cpu.Architecture -eq 12 # its Hyper-V only runs systems for ARM
    feature = "$($state.State)"
    # Once Hyper-V runs, Windows itself is a guest of it and the processor no longer reports the setting.
    virtualization = [bool]($system.HypervisorPresent -or ($cpu.VirtualizationFirmwareEnabled -and -not $enabled))
    hyperV = $enabled
    cables = @(Get-NetAdapter -Physical | Where-Object { $_.Status -eq 'Up' -and $_.MediaType -eq '802.3' }).Count
    # Empty in a remote session. Otherwise it tells whether somebody else gave the administrator password.
    otherUser = [bool]($system.UserName -and $system.UserName -ne [Security.Principal.WindowsIdentity]::GetCurrent().Name)
  }
}

# The drives that a VPS can live on: built in, unlocked, and with the rights that keep other people out.
function Get-Drives {
  Get-Volume | Where-Object { $_.DriveLetter -and "$($_.DriveType)" -eq 'Fixed' -and $_.FileSystem -in 'NTFS', 'ReFS' } | ForEach-Object {
    $number = (Get-Partition -DriveLetter $_.DriveLetter -ErrorAction SilentlyContinue).DiskNumber
    # Empty for a disk that Windows builds out of others.
    $disk = if ($null -ne $number) { Get-PhysicalDisk | Where-Object { $_.DeviceId -eq "$number" } }
    if ("$($disk.BusType)" -ne 'USB') {
      @{
        letter = "$($_.DriveLetter)"
        label = "$($_.FileSystemLabel)"
        kind = "$($disk.MediaType)"
        free = $_.SizeRemaining
        size = $_.Size
        isSystem = "$($_.DriveLetter):" -eq $env:SystemDrive
      }
    }
  }
}

function New-Vps {
  $folder = $request.folder
  $disk = Join-Path $folder 'disk.vhdx'
  if (Get-VM | Where-Object { $_.Name -eq $request.name }) { throw "a virtual machine named '$($request.name)' exists already" }
  Convert-VHD -Path $request.image -DestinationPath $disk -VHDType Dynamic
  Resize-VHD -Path $disk -SizeBytes ([int64]$request.diskGB * 1GB)

  # Every Windows 10 and 11 has this switch, under a name that depends on the language.
  $standard = Get-VMSwitch -Id 'c08cb7b8-9b3c-408e-8e30-5e16a3aeb444'
  $vm = New-VM -Name $request.name -Generation 2 -Path $folder -VHDPath $disk -MemoryStartupBytes ([int64]$request.startupGB * 1GB) -SwitchName $standard.Name
  Set-VMProcessor -VM $vm -Count $request.cpu
  Set-VMMemory -VM $vm -DynamicMemoryEnabled $true -MinimumBytes ([int64]$request.minGB * 1GB) -MaximumBytes ([int64]$request.maxGB * 1GB) -Buffer 20
  # Only the owner decides that it starts with Windows, see 'autostart'. A checkpoint would quietly eat the disk.
  Set-VM -VM $vm -AutomaticStartAction $request.autoStart -AutomaticStopAction ShutDown -CheckpointType Disabled
  Set-VMFirmware -VM $vm -EnableSecureBoot On -SecureBootTemplate 'MicrosoftUEFICertificateAuthority'
  # The usual address keeps the settings in the modem valid after a new installation. Only the main VPS has one.
  $mac = $request.mac
  $taken = @(Get-VM | Where-Object { $_.Name -ne $request.name } | Get-VMNetworkAdapter).MacAddress
  while (-not $mac -or $taken -contains $mac) { $mac = '00155D{0:X6}' -f (Get-Random -Minimum 0x100000 -Maximum 0xFFFFFF) }
  Set-VMNetworkAdapter -VMNetworkAdapter @(Get-VMNetworkAdapter -VM $vm)[0] -StaticMacAddress $mac
  Add-VMDvdDrive -VM $vm -Path $request.cd
  Set-VMFirmware -VM $vm -FirstBootDevice @(Get-VMHardDiskDrive -VM $vm)[0]
  Set-VMComPort -VM $vm -Number 1 -Path $request.pipe
}

function Get-Vps {
  if ($request.id) {
    $found = @(Get-VM | Where-Object { "$($_.Id)" -eq $request.id })
    if ($found.Count -ne 1) { throw 'this virtual machine is gone' }
    return $found[0]
  }
  $found = @(Get-VM | Where-Object { $_.Name -eq $request.name })
  if ($found.Count -ne 1) { throw "there must be exactly one virtual machine named '$($request.name)', found $($found.Count)" }
  $found[0]
}

# What is below our folders is ours. No -like: a folder may have [ in its name, and vps-test is not in vps.
function Test-Ours($path) {
  foreach ($folder in $request.folders) {
    if ($folder -and "$path\".StartsWith("$folder\", [StringComparison]::OrdinalIgnoreCase)) { return $true }
  }
  $false
}

# Before the restart, and once somebody turned Hyper-V off, there are no commands to ask.
function Get-Machines { if (Get-Service vmms -ErrorAction SilentlyContinue) { Get-VM } }

# The switch between the network cable and the VPS. New-VMSwitch in hyperv.ps1 leaves this note.
function Get-OurSwitch { if (Get-Service vmms -ErrorAction SilentlyContinue) { Get-VMSwitch | Where-Object { $_.Notes -eq 'Made by VPS Control' } } }

function Test-Route { [bool](Get-NetRoute -DestinationPrefix '0.0.0.0/0' -ErrorAction SilentlyContinue) }

try {
  $request = $env:VPS_AGENT_REQUEST | ConvertFrom-Json
  $result = $null
  switch -CaseSensitive ($request.action) {
    'facts' { $result = Get-Facts }
    'drives' { $result = @(Get-Drives) }
    'enable' { $result = (Enable-WindowsOptionalFeature -Online -FeatureName $feature -All -NoRestart -WarningAction SilentlyContinue).RestartNeeded }
    'resume' {
      # A task instead of a Run key: it starts with administrator rights, without asking again.
      $me = [Security.Principal.WindowsIdentity]::GetCurrent().Name
      Register-ScheduledTask -TaskName $task -Force `
        -Action (New-ScheduledTaskAction -Execute $request.program -Argument 'resume') `
        -Trigger (New-ScheduledTaskTrigger -AtLogOn -User $me) `
        -Principal (New-ScheduledTaskPrincipal -UserId $me -LogonType Interactive -RunLevel Highest) `
        -Settings (New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -ExecutionTimeLimit ([TimeSpan]::Zero)) | Out-Null
    }
    'task' { $result = [bool](Get-ScheduledTask -TaskName $task -ErrorAction SilentlyContinue) }
    'forget' { Get-ScheduledTask -TaskName $task -ErrorAction SilentlyContinue | Unregister-ScheduledTask -Confirm:$false }
    'exists' { $result = [bool](Get-VM | Where-Object { $_.Name -eq $request.name }) }
    'shared' { $result = @(Get-VMSwitch | Where-Object { "$($_.SwitchType)" -eq 'External' }).Count -gt 0 }
    'create' { New-Vps }
    'machines' {
      $all = @(Get-Machines)
      $mine = @($all | Where-Object { Test-Ours $_.Path })
      $others = @($all | Where-Object { -not (Test-Ours $_.Path) })
      $result = @{
        mine = @($mine | ForEach-Object {
          @{ id = "$($_.Id)"; name = $_.Name; state = "$($_.State)"; path = $_.Path; cpu = $_.ProcessorCount; memory = $_.MemoryAssigned }
        })
        # Their disks would be deleted together with our folder.
        strangers = @($others | Where-Object { @(Get-VMHardDiskDrive -VM $_ | Where-Object { Test-Ours $_.Path }).Count -gt 0 } | ForEach-Object { $_.Name })
        others = $others.Count
      }
    }
    'stop' {
      # The guest shuts down cleanly. -Force only skips the prompt, and cuts power if the guest takes over 5 minutes.
      $vm = Get-Vps
      if ($vm.State -notin 'Off', 'Saved') { Stop-VM -VM $vm -Force }
    }
    'start' { $vm = Get-Vps; if ($vm.State -in 'Off', 'Saved') { Start-VM -VM $vm } }
    'autostart' {
      $vm = Get-Vps
      if ($request.autoStart) { Set-VM -VM $vm -AutomaticStartAction $request.autoStart } else { $result = "$($vm.AutomaticStartAction)" }
    }
    'ready' {
      # Right after Windows starts, Hyper-V takes a while.
      for ($try = 1; ; $try++) {
        try { Get-VM | Out-Null; break } catch { if ($try -ge 40) { throw } }
        Start-Sleep -Seconds 3
      }
    }
    'eject' {
      for ($try = 1; ; $try++) {
        try { Get-VMDvdDrive -VM (Get-Vps) | Remove-VMDvdDrive; break } catch { if ($try -ge 10) { throw } }
        Start-Sleep -Seconds 3
      }
    }
    'awake' {
      foreach ($setting in 'standby-timeout-ac', 'hibernate-timeout-ac') {
        powercfg.exe /change $setting 0 | Out-Null
        if ($LASTEXITCODE -ne 0) { throw "powercfg could not change $setting (code $LASTEXITCODE)" }
      }
    }
    'remove' {
      $vm = Get-Vps
      if (-not (Test-Ours $vm.Path)) { throw 'this virtual machine was not made by VPS Setup' }
      if ($vm.State -notin 'Off', 'Saved') { Stop-VM -VM $vm -TurnOff -Force }
      Remove-VM -VM $vm -Force
    }
    'switches' {
      # The folders are those of the machines that go. One that stays keeps its switch, also when it is another VPS of ours.
      $result = @{ ours = @(); shared = @(); unsure = @() }
      if (Get-Service vmms -ErrorAction SilentlyContinue) {
        $used = @(Get-VM | Where-Object { -not (Test-Ours $_.Path) } | Get-VMNetworkAdapter).SwitchName
        $result.ours = @(Get-OurSwitch | Where-Object { $used -notcontains $_.Name } | ForEach-Object { $_.Name })
        $result.shared = @(Get-OurSwitch | Where-Object { $used -contains $_.Name } | ForEach-Object { $_.Name })
        # The first versions left no note.
        $result.unsure = @(Get-VMSwitch | Where-Object { $_.Name -eq 'LAN' -and "$($_.SwitchType)" -eq 'External' -and -not $_.Notes } | ForEach-Object { $_.Name })
      }
    }
    'network' {
      # The machines that go are gone by now. Whatever still uses the switch keeps it, as 'switches' says.
      $used = @(Get-Machines | Get-VMNetworkAdapter).SwitchName
      $ours = @(Get-OurSwitch | Where-Object { $used -notcontains $_.Name })
      if ($ours.Count -eq 0) { break }
      $wasOnline = Test-Route
      $ours | Remove-VMSwitch -Force
      # The cable belongs to Windows again. The answer names it when no way to the internet comes back.
      for ($try = 1; $wasOnline -and -not (Test-Route); $try++) {
        if ($try -gt 20) { $result = "$(@(Get-NetAdapter -Physical | Where-Object { $_.Status -eq 'Up' -and $_.MediaType -eq '802.3' })[0].Name)"; break }
        Start-Sleep -Seconds 3
      }
    }
    # Windows made these when somebody pressed "Allow".
    'firewall' { $result = @(Get-NetFirewallApplicationFilter | ForEach-Object { $_.Program } | Where-Object { $_ -and $_ -ne 'Any' }) }
    'unblock' { Get-NetFirewallApplicationFilter | Where-Object { $request.programs -contains $_.Program } | Get-NetFirewallRule | Remove-NetFirewallRule }
    'disable' { $result = (Disable-WindowsOptionalFeature -Online -FeatureName $feature -NoRestart -WarningAction SilentlyContinue).RestartNeeded }
    default { throw 'unknown action' }
  }
  $answer = @{ result = $result }
} catch {
  $answer = @{ error = $_.Exception.Message }
}
ConvertTo-Json -InputObject $answer -Depth 4 -Compress
