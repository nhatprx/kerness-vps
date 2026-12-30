package elevate

import (
	"bytes"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"unicode/utf16"

	"golang.org/x/sys/windows"
)

// The account of a service has a profile like a person: a folder and a part of the registry. When the service has run, Windows
// can keep that open until it restarts, also long after the service is gone, and then nobody can delete the profile. So
// Windows gets a task for its next start. It deletes the profile and then itself, and leaves nothing of ours behind.
//
// MoveFileEx could also delete the files at the next start, but not the entry in the registry. It would leave the folder when
// there is one more file in it by then, and it would take the profile away from a service that was installed again meanwhile.

func profileTask(service string) string { return service + " profile" }

// DeleteProfileAtRestart needs administrator rights. Doing it twice does no harm.
func DeleteProfileAtRestart(service, folder string) error {
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return err
	}
	files, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	if err != nil {
		return err
	}
	// The task gets all rights, so its text must not be where others can change it. vps-setup knows folders with this name.
	dir, err := os.MkdirTemp(files, "vps-control-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	text := []byte{0xff, 0xfe}
	for _, unit := range utf16.Encode([]rune(profileTaskXML(service, folder, system))) {
		text = binary.LittleEndian.AppendUint16(text, unit)
	}
	path := filepath.Join(dir, "task.xml")
	if err := os.WriteFile(path, text, 0o600); err != nil {
		return err
	}
	if _, err := schtasks("/Create", "/TN", profileTask(service), "/XML", path, "/F"); err != nil {
		return fmt.Errorf("Could not leave the profile of the service to the next start of Windows: %w", err)
	}
	return nil
}

// GoesAtRestart says whether that task is there. Everybody may see it.
func GoesAtRestart(service string) (bool, error) {
	isThere, err := schtasks("/Query", "/TN", profileTask(service))
	if !isThere && errors.As(err, new(*exec.ExitError)) { // it says so for a task that is not there
		return false, nil
	}
	return isThere, err
}

// KeepProfile takes DeleteProfileAtRestart back.
func KeepProfile(service string) error {
	if isThere, err := GoesAtRestart(service); !isThere || err != nil {
		return err
	}
	_, err := schtasks("/Delete", "/TN", profileTask(service), "/F")
	return err
}

func schtasks(args ...string) (ok bool, err error) {
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return false, err
	}
	out, err := exec.Command(filepath.Join(system, "schtasks.exe"), args...).CombinedOutput()
	if err != nil {
		return false, fmt.Errorf("%w %s", err, bytes.TrimSpace(out))
	}
	return true, nil
}

// profileScript asks Windows for the profile by its class for that, as the scripts of Microsoft do. After an error it tries
// again, and after some minutes it waits for the next start. It is one line without a double quote, because it is an
// argument of PowerShell. So there is no file that could stay.
func profileScript(service, folder, schtasks string) string {
	quote := func(text string) string { return "'" + strings.ReplaceAll(text, "'", "''") + "'" }
	return strings.Join([]string{
		"$ErrorActionPreference = 'Stop'; foreach ($try in 1..30) { try {",
		"if (-not (Test-Path", quote(`HKLM:\SYSTEM\CurrentControlSet\Services\` + service) + ")) {", // or it is installed again
		"Get-WmiObject Win32_UserProfile -Filter", quote("SID='" + ServiceSID(service) + "'"), "| ForEach-Object { $_.Delete() };",
		"if (Test-Path -LiteralPath", quote(folder) + ") { [IO.Directory]::Delete(" + quote(folder) + ", $true) } };",
		schtasks, "/Delete /TN", quote(profileTask(service)), "/F; exit",
		"} catch { Start-Sleep -Seconds 10 } }",
	}, " ")
}

// profileTaskXML is a task that everybody may read, so that a look without administrator rights knows about it too.
func profileTaskXML(service, folder, system string) string {
	text := func(s string) string {
		var b strings.Builder
		_ = xml.EscapeText(&b, []byte(s))
		return b.String()
	}
	script := profileScript(service, folder, filepath.Join(system, "schtasks.exe"))
	return `<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <RegistrationInfo>
    <Author>VPS Control</Author>
    <Description>` + text("Deletes what is left of the service "+service+" when Windows starts, and then this task.") + `</Description>
    <SecurityDescriptor>D:(A;;FA;;;BA)(A;;FA;;;SY)(A;;FR;;;AU)</SecurityDescriptor>
  </RegistrationInfo>
  <Triggers>
    <BootTrigger />
  </Triggers>
  <Principals>
    <Principal id="System">
      <UserId>S-1-5-18</UserId>
      <RunLevel>HighestAvailable</RunLevel>
    </Principal>
  </Principals>
  <Settings>
    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>
    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>
    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>
    <ExecutionTimeLimit>PT1H</ExecutionTimeLimit>
  </Settings>
  <Actions Context="System">
    <Exec>
      <Command>` + text(filepath.Join(system, "WindowsPowerShell", "v1.0", "powershell.exe")) + `</Command>
      <Arguments>` + text(`-NoProfile -NonInteractive -Command "`+script+`"`) + `</Arguments>
    </Exec>
  </Actions>
</Task>
`
}
