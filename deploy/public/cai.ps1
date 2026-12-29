# VPS Control installer. Downloads one program, checks it, and starts it with administrator rights.
# Options for the program go in $env:VPS_SETUP, for example '-name vps-test'.
& {
  $ErrorActionPreference = 'Stop'
  $version = '@VERSION@'
  $sha256 = '@SHA256@'
  if (-not [Environment]::Is64BitOperatingSystem) { throw 'Windows 64-bit is required.' }
  # 1 means that Smart App Control only lets signed programs start. These are not signed.
  $control = Get-ItemProperty 'HKLM:\SYSTEM\CurrentControlSet\Control\CI\Policy' -ErrorAction SilentlyContinue
  if ($control -and $control.VerifiedAndReputablePolicyState -eq 1) {
    throw 'Smart App Control is on and blocks this installer. Turn it off in Windows Security > App & browser control > Smart App Control, then try again.'
  }
  [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12
  $program = Join-Path $env:TEMP 'vps-setup.exe'
  Write-Host 'Downloading VPS Control...'
  (New-Object Net.WebClient).DownloadFile("https://github.com/nhatprx/vps-setup/releases/download/$version/vps-setup.exe", $program)
  if ((Get-FileHash -LiteralPath $program -Algorithm SHA256).Hash -ne $sha256) {
    Remove-Item -LiteralPath $program
    throw 'The download is damaged. Please try again.'
  }
  $start = @{ FilePath = $program; Verb = 'RunAs' }
  if ($env:VPS_SETUP) { $start.ArgumentList = $env:VPS_SETUP }
  Start-Process @start
}
