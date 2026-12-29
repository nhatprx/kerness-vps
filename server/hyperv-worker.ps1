# Long-lived worker: reads one JSON request per line on stdin, writes one JSON reply per line on stdout.
# Only the actions in the switch below exist; request values are used as parameters, never as code.
# Keep this file ASCII-only: Windows PowerShell 5.1 misreads UTF-8 without a BOM.
param([Parameter(Mandatory)][string]$VmName)
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
$utf8 = New-Object System.Text.UTF8Encoding($false)
$reader = New-Object System.IO.StreamReader([Console]::OpenStandardInput(), $utf8)
$writer = New-Object System.IO.StreamWriter([Console]::OpenStandardOutput(), $utf8)
$writer.AutoFlush = $true
$epoch = [DateTime]::SpecifyKind([DateTime]'1970-01-01', 'Utc')

function Get-TargetVm {
  # Exact match on purpose: Get-VM -Name treats * and ? as wildcards.
  $found = @(Get-VM | Where-Object { $_.Name -eq $VmName })
  if ($found.Count -eq 0) { throw "VM_NOT_FOUND" }
  if ($found.Count -gt 1) { throw "VM_NAME_NOT_UNIQUE" }
  $found[0]
}
function Get-TargetCheckpoint($vm, [string]$id) {
  $cp = @(Get-VMSnapshot -VM $vm | Where-Object { $_.Id.ToString() -eq $id })
  if ($cp.Count -ne 1) { throw "CHECKPOINT_NOT_FOUND" }
  $cp[0]
}

while ($null -ne ($line = $reader.ReadLine())) {
  if (-not $line.Trim()) { continue }
  $id = $null
  try {
    $req = $line | ConvertFrom-Json
    $id = $req.id
    $vm = Get-TargetVm
    $result = $null
    switch -CaseSensitive ($req.action) {
      'status' {
        $nics = @($vm.NetworkAdapters)
        $result = @{
          name = $vm.Name; state = $vm.State.ToString(); uptimeSec = [math]::Floor($vm.Uptime.TotalSeconds)
          cpuCount = $vm.ProcessorCount; hostCpuUsage = $vm.CPUUsage
          memoryAssigned = $vm.MemoryAssigned; memoryStartup = $vm.MemoryStartup; dynamicMemory = $vm.DynamicMemoryEnabled
          autoStart = $vm.AutomaticStartAction.ToString()
          switchName = (@($nics | ForEach-Object { $_.SwitchName }) -join ', ')
          ips = @($nics | ForEach-Object { $_.IPAddresses } | Where-Object { $_ })
        }
      }
      'start'    { Start-VM -VM $vm }
      # -Force skips prompts; the guest still shuts down cleanly and gets up to 5 minutes to do so.
      'shutdown' { Stop-VM -VM $vm -Force }
      'restart'  { Restart-VM -VM $vm -Type Reboot -Force }
      'turnoff'  { Stop-VM -VM $vm -TurnOff -Force }
      'checkpoints' {
        $result = @(Get-VMSnapshot -VM $vm | ForEach-Object {
          @{
            id = $_.Id.ToString(); name = $_.Name
            createdAt = [math]::Floor(($_.CreationTime.ToUniversalTime() - $epoch).TotalMilliseconds)
            parentId = $(if ($_.ParentSnapshotId) { $_.ParentSnapshotId.ToString() } else { $null })
          }
        })
      }
      'checkpoint-create'  { Checkpoint-VM -VM $vm -SnapshotName ([string]$req.args.name) }
      'checkpoint-restore' { Restore-VMSnapshot -VMSnapshot (Get-TargetCheckpoint $vm $req.args.id) -Confirm:$false }
      'checkpoint-delete'  { Remove-VMSnapshot -VMSnapshot (Get-TargetCheckpoint $vm $req.args.id) -Confirm:$false }
      'configure' {
        if ($vm.State -ne 'Off') { throw "VM_MUST_BE_OFF" }
        $bytes = [int64]$req.args.memoryMB * 1MB
        Set-VMProcessor -VM $vm -Count ([int]$req.args.cpuCount)
        if ($req.args.dynamicMemory) {
          $min = [math]::Min($vm.MemoryMinimum, $bytes)
          Set-VMMemory -VM $vm -DynamicMemoryEnabled $true -StartupBytes $bytes -MinimumBytes $min -MaximumBytes $bytes
        } else {
          Set-VMMemory -VM $vm -DynamicMemoryEnabled $false -StartupBytes $bytes
        }
        Set-VM -VM $vm -AutomaticStartAction ([string]$req.args.autoStart)
      }
      default { throw "UNKNOWN_ACTION" }
    }
    $reply = @{ id = $id; ok = $true; result = $result }
  } catch {
    $reply = @{ id = $id; ok = $false; error = $_.Exception.Message; category = $_.CategoryInfo.Category.ToString() }
  }
  $writer.WriteLine((ConvertTo-Json -InputObject $reply -Depth 6 -Compress))
}
