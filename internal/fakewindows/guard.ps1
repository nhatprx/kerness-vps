# Runs FAKE_SCRIPT with the commands of the module FAKE_MODULE. Nothing of it runs before each command that it names is
# known to be a fake one or harmless: a developer's PC can have a real VPS.
# Keep this file ASCII-only: Windows PowerShell 5.1 misreads UTF-8 without a BOM.
$ErrorActionPreference = 'Stop'
# A command without a fake must be missing, instead of coming from the real module.
$global:PSModuleAutoLoadingPreference = 'None'
foreach ($name in 'Microsoft.PowerShell.Management', 'Microsoft.PowerShell.Utility') {
  Import-Module "$PSHOME/Modules/$name/$name.psd1"
}
Import-Module $env:FAKE_MODULE -DisableNameChecking

function Confirm-Harmless {
  $harmless = 'ConvertFrom-Json', 'ConvertTo-Json', 'ForEach-Object', 'Get-Random', 'Join-Path', 'New-Object', 'Out-Null', 'Where-Object'
  $problems = $null
  $code = [Management.Automation.Language.Parser]::ParseFile($env:FAKE_SCRIPT, [ref]$null, [ref]$problems)
  if ($problems) { throw "$($problems[0])" }
  $own = @($code.FindAll({ $args[0] -is [Management.Automation.Language.FunctionDefinitionAst] }, $true) | ForEach-Object { $_.Name })
  foreach ($call in $code.FindAll({ $args[0] -is [Management.Automation.Language.CommandAst] }, $true)) {
    $name = $call.GetCommandName()
    if (-not $name) { throw "nobody can tell what this runs: $call" }
    if ($own -contains $name) { continue }
    $command = Get-Command $name -ErrorAction SilentlyContinue
    $isReal = $command.ModuleName -like 'Microsoft.PowerShell.*' -and $harmless -contains $name
    if (-not $isReal -and "$($command.Module.Path)" -ne $env:FAKE_MODULE) { throw "$name has no fake" }
  }
}

Confirm-Harmless
# Like -File runs it: in the global scope, where modules find $ErrorActionPreference.
. $env:FAKE_SCRIPT
