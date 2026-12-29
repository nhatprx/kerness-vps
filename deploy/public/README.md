# VPS Control

Turns a Windows PC into the home of your own Linux server, with a dashboard. Open **PowerShell** and paste:

```powershell
irm https://raw.githubusercontent.com/nhatprx/vps-setup/main/cai.ps1 | iex
```

While this repository is private, that line cannot download anything. Get `vps-setup.exe` from *Releases* instead, and double-click it.

Press **Yes** when Windows asks. Setup then asks for a name, the drive, and two passwords: one for the dashboard and one for root. Windows restarts once to turn on Hyper-V. After you sign in again, setup goes on by itself. Opening it later updates the programs on Windows.

**You need:** Windows 10 or 11 Pro, 64-bit. Virtualization turned on in the BIOS. 8 GB of memory. A built-in drive with 60 GB of free space. A network cable.

**What it does:** turns on Hyper-V, downloads Ubuntu from ubuntu.com, makes the virtual machine `vps` on the drive that you choose, connects it to your home network, installs the dashboard in it, installs `vps-agent` and `vps-connect` on Windows, and stops Windows from going to sleep while it is plugged in.

**To remove everything:** in Windows open *Settings*, *Apps*, *VPS Control*, *Uninstall*. Or open `vps-setup.exe` again and choose *Remove*. This deletes the VPS with all of its data.

Keys and passwords are made on your PC. There are none in this repository.

To only try it, next to a VPS that you have: set `$env:VPS_SETUP='-name vps-test'` before you paste the line.
