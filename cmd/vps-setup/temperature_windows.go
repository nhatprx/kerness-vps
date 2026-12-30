package main

import (
	"archive/zip"
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"

	"vps-control/internal/hostupdate"
	"vps-control/internal/release"
	"vps-control/internal/temperature"
	"vps-control/internal/terminal"
)

// The temperature of the CPU is only for a driver in the kernel. PawnIO is one, made by others. It takes commands from
// administrators and Windows only, and VPS Agent is neither, on purpose. So a third service asks the driver: it reads one
// number every few seconds, and nobody can tell it anything. See internal/temperature.
const (
	readerService = "vps-temperature"

	temperatureFolder = "temperature"
	// madeByUs has the version of the PawnIO that this program has installed. Without it, somebody else did, and PawnIO stays.
	madeByUs = "pawnio.txt"

	pawnioFolder = "PawnIO" // in Program Files. Its installer takes no other one
	pawnioKey    = `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\PawnIO`
	pawnioKey32  = `SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall\PawnIO`
	pawnioMaker  = "namazso, see https://pawnio.eu"
)

// download is a file of the makers of PawnIO, which cannot change without a new version of this program.
type download struct {
	version, url, sha256 string
	size                 int64
}

var (
	pawnioSetup = download{"2.2.0", "https://github.com/namazso/PawnIO.Setup/releases/download/2.2.0/PawnIO_setup.exe",
		"1f519a22e47187f70a1379a48ca604981c4fcf694f4e65b734aaa74a9fba3032", 3410960}
	pawnioModules = download{"0.2.12", "https://github.com/namazso/PawnIO.Modules/releases/download/0.2.12/release_0_2_12.zip",
		"09698897ce19b92f1043a2e322cfcf0b1fe823e0b576971b178a65244fb0af9d", 83556}
)

// readerParts is what exists only once on a computer, like pc.
type readerParts struct {
	register func(program string) error // also starts it, or starts it again
	remove   func() error
	restart  func(context.Context) error // does nothing without the service
	run      func(ctx context.Context, program string, args ...string) (code int, err error)
	get      func(ctx context.Context, d download) ([]byte, error)
	isSigned func(path string) error
	board    temperature.Board
	firstIn  time.Duration // how long the first number may take
}

func realReader() readerParts {
	return readerParts{registerReader, removeReader, restartReader, runInstaller, fetch, checkSignature, temperature.Public, 30 * time.Second}
}

func (in installer) temperatureDir() string { return filepath.Join(in.programDir(), temperatureFolder) }

func (in installer) cpu() temperature.CPU { return temperature.FindCPU(in.pc.machine.value) }

// pawnIO is the version of the PawnIO on this PC, whoever has installed it, or "".
func (in installer) pawnIO() (string, error) {
	for _, path := range []string{pawnioKey, pawnioKey32} {
		has, err := in.pc.machine.has(path)
		if err != nil {
			return "", err
		}
		if has {
			version, err := in.pc.machine.value(path, "DisplayVersion")
			return cmp.Or(version, "of an unknown version"), err
		}
	}
	return "", nil
}

// isPawnIOOurs is false when somebody has put another version there since.
func (in installer) isPawnIOOurs(version string) bool {
	raw, err := os.ReadFile(filepath.Join(in.temperatureDir(), madeByUs))
	return err == nil && version != "" && string(raw) == version
}

// temperature is the command. turn is "on", "off" or "".
func (in installer) temperature(ctx context.Context, turn string) error {
	switch turn {
	case "on":
		return in.temperatureOn(ctx)
	case "off":
		return in.temperatureOff(ctx)
	}
	return in.showTemperature()
}

// measures says whether the temperature is on. It works without administrator rights.
func (in installer) measures() (isOn, isPossible bool) {
	state, err := in.pc.service(readerService)
	return state != "", err == nil && (state != "" || in.cpu().IsSupported())
}

func (in installer) showTemperature() error {
	state, err1 := in.pc.service(readerService)
	version, err2 := in.pawnIO()
	if err := errors.Join(err1, err2); err != nil {
		return err
	}
	cpu := in.cpu()
	reading, isThere := in.pc.reader.board.Latest()
	now, hint := "not measured", "To show it in the dashboard: vps temperature on"
	switch {
	case isThere && reading.Problem == "":
		now, hint = inCelsius(reading.Celsius), "To stop that: vps temperature off"
	case isThere:
		now, hint = "not known. "+reading.Problem, "To set it up again: vps temperature on"
	case !cpu.IsSupported():
		hint = "This kind of CPU is not supported."
	case state != "":
		now, hint = "not known. The service "+readerService+" gives no number", "To set it up again: vps temperature on"
	}
	driver := "not installed"
	if version != "" {
		driver = version + ", not from VPS Control"
		if in.isPawnIOOurs(version) {
			driver = version + ", installed by VPS Control"
		}
	}
	in.screen.Card("Temperature of the CPU", "", terminal.Row{Name: "CPU", Text: cmp.Or(cpu.Name, "not known")}, terminal.Row{Name: "Now", Text: now},
		terminal.Row{Name: "Service", Text: cmp.Or(state, "not installed")}, terminal.Row{Name: "Driver PawnIO", Text: driver}, terminal.Row{Text: hint})
	return nil
}

func inCelsius(celsius float64) string { return fmt.Sprintf("%.0f °C", celsius) }

func (in installer) temperatureOn(ctx context.Context) error {
	if !in.cpu().IsSupported() {
		return errors.New("VPS Control cannot read the temperature of this kind of CPU. It knows those of Intel, and of AMD since Ryzen")
	}
	program, err := in.readerProgram(ctx)
	if err != nil {
		return err
	}
	if r, ok := in.pc.reader.board.Latest(); ok && r.Problem == "" {
		in.screen.Success("It is on already", terminal.Row{Text: "Your CPU has " + inCelsius(r.Celsius) + ". To stop that: vps temperature off"})
		return nil
	}
	before, err := in.foundTemperature(ctx)
	if err != nil {
		return err
	}
	version, err := in.pawnIO()
	if err != nil {
		return err
	}
	if ok, err := in.askForDriver(version); err != nil || !ok {
		return err
	}
	const preparing, installing, measuring = "Get what is needed", "Install the driver PawnIO", "Measure"
	names := []string{preparing, installing, measuring}
	if version != "" {
		names = []string{preparing, measuring}
	}
	steps := in.screen.Steps(names...)
	defer steps.End()
	var setup []byte
	err = steps.Run(preparing, func(step *terminal.Step) (err error) {
		step.Detail("From the makers of PawnIO, at GitHub")
		if version == "" {
			if setup, err = in.pc.reader.get(ctx, pawnioSetup); err != nil {
				return err
			}
		}
		return in.placeModule(ctx)
	})
	needsRestart := false
	if err == nil && version == "" {
		err = steps.Run(installing, func(*terminal.Step) (err error) {
			needsRestart, err = in.installPawnIO(ctx, setup)
			return err
		})
	}
	var first temperature.Reading
	if err == nil {
		err = steps.Run(measuring, func(*terminal.Step) (err error) {
			began := temperature.Now()
			if err := in.pc.reader.register(program); err != nil || needsRestart {
				return err
			}
			first, err = in.firstReading(ctx, began)
			return err
		})
	}
	steps.End()
	if err != nil && len(before) > 0 { // perhaps only GitHub does not answer, and the rest works later
		return err
	}
	if err != nil { // a driver that nobody uses shall not stay
		undone := in.removeTemperature(context.WithoutCancel(ctx))
		if undone == nil {
			return fmt.Errorf("%w\n\nWhat this command had changed is undone", err)
		}
		return errors.Join(err, undone)
	}
	if needsRestart {
		in.screen.Success("The driver is installed", terminal.Row{Text: "It begins to work when you restart Windows. Then the dashboard shows the temperature of the CPU."})
		return nil
	}
	in.screen.Success("Your CPU has "+inCelsius(first.Celsius), terminal.Row{Text: "The dashboard shows it in a few seconds. To stop that: vps temperature off"})
	return nil
}

// readerProgram is the installed program, which has to know the service. This one can be a newer download.
func (in installer) readerProgram(ctx context.Context) (string, error) {
	agent, err := in.pc.service(agentService)
	if err != nil {
		return "", err
	}
	program := filepath.Join(in.programDir(), setupFile)
	if agent == "" || !exists(program) {
		return "", errors.New("There is no VPS on this PC that could show the temperature. Set one up first")
	}
	if release.Version != "" && !strings.EqualFold(in.pc.self, program) && hostupdate.VersionOf(ctx, program) != release.Version {
		return "", errors.New("The programs on this PC have another version than this one. Update them first, then try again")
	}
	return program, nil
}

func (in installer) askForDriver(version string) (bool, error) {
	text := "Windows shows the temperature of the CPU only to a kernel driver: a program that runs inside Windows itself, with more rights than any other, so a mistake in it can stop the whole PC. " +
		"VPS Control would download and install PawnIO " + pawnioSetup.version + ", which is made by others: " + pawnioMaker + "."
	yes := terminal.Option{Name: "Yes", Detail: "install it. vps temperature off removes it again"}
	if version != "" {
		text = "Windows shows the temperature of the CPU only to a kernel driver: a program that runs inside Windows itself, with more rights than any other. " +
			"The driver PawnIO is on this PC already (" + version + "), made by others: " + pawnioMaker + ". VPS Control would use it, and never remove it."
		if in.isPawnIOOurs(version) {
			return true, nil // somebody has agreed before, and only sets it up again
		}
		yes.Detail = "use it"
	}
	in.screen.Say("Show the temperature of the CPU", text)
	chosen, err := in.screen.Choose([]terminal.Option{{Name: "No", Detail: "leave everything as it is"}, yes})
	return chosen == 1, err
}

// placeModule gets the commands for this CPU, which PawnIO runs. Only administrators can change them there, and PawnIO takes none
// that its makers have not signed.
func (in installer) placeModule(ctx context.Context) error {
	raw, err := in.pc.reader.get(ctx, pawnioModules)
	if err != nil {
		return err
	}
	name := in.cpu().Module()
	module, err := fromZip(raw, name)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(in.temperatureDir(), 0o755); err != nil {
		return err
	}
	return replaceFile(filepath.Join(in.temperatureDir(), name), module)
}

func fromZip(raw []byte, name string) ([]byte, error) {
	files, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return nil, err
	}
	file, err := files.Open(name)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return io.ReadAll(io.LimitReader(file, 1<<20))
}

func (in installer) installPawnIO(ctx context.Context, setup []byte) (needsRestart bool, err error) {
	dir, err := in.pc.newPrivateFolder("pawnio-") // nobody can exchange the file before it runs
	if err != nil {
		return false, err
	}
	defer func() { _ = patiently(func() error { return os.RemoveAll(dir) }) }()
	program := filepath.Join(dir, "PawnIO_setup.exe")
	if err := os.WriteFile(program, setup, 0o700); err != nil {
		return false, err
	}
	if err := in.pc.reader.isSigned(program); err != nil {
		return false, fmt.Errorf("Windows does not accept the signature of the installer of PawnIO, so it was not started: %w", err)
	}
	// Before it runs. When the power goes in the middle, a removal still knows whose driver that is.
	if err := replaceFile(filepath.Join(in.temperatureDir(), madeByUs), []byte(pawnioSetup.version)); err != nil {
		return false, err
	}
	code, err := in.pc.reader.run(ctx, program, "-install", "-silent")
	if err != nil {
		return false, err
	}
	if version, err := in.pawnIO(); err != nil || version == "" {
		return false, errors.Join(fmt.Errorf("The installer of PawnIO did not install it. It ended with code %d (0x%X)", code, uint32(code)), err)
	}
	return code == int(windows.ERROR_SUCCESS_REBOOT_REQUIRED), nil
}

// firstReading waits for a number that is newer than since.
func (in installer) firstReading(ctx context.Context, since int64) (temperature.Reading, error) {
	problem := "The service " + readerService + " gives no number"
	for deadline := time.Now().Add(in.pc.reader.firstIn); time.Now().Before(deadline); {
		if r, ok := in.pc.reader.board.Latest(); ok && r.At >= since {
			if r.Problem == "" {
				return r, nil
			}
			problem = r.Problem
		}
		if err := sleep(ctx, 200*time.Millisecond); err != nil {
			return temperature.Reading{}, err
		}
	}
	return temperature.Reading{}, errors.New(problem)
}

func (in installer) temperatureOff(ctx context.Context) error {
	list, err := in.foundTemperature(ctx)
	if err != nil {
		return err
	}
	if len(list) == 0 {
		in.screen.Success("It is off already", terminal.Row{Text: "The dashboard does not show the temperature of the CPU."})
		return nil
	}
	const removing = "Stop measuring the temperature"
	steps := in.screen.Steps(removing)
	defer steps.End()
	if err := steps.Run(removing, func(*terminal.Step) error { return in.removeTemperature(ctx) }); err != nil {
		return err
	}
	steps.End()
	var rows []terminal.Row
	if version, err := in.pawnIO(); err == nil && version != "" {
		rows = append(rows, terminal.Row{Name: "PawnIO", Text: "It stays, because VPS Control did not install the one that is here. You can remove it in Settings, Apps."})
	}
	in.screen.Success("The temperature of the CPU is not measured any more", rows...)
	return nil
}

func (in installer) temperatureTrace() trace {
	return trace{name: "Temperature of the CPU", found: in.foundTemperature,
		remove: func(ctx context.Context, _ *terminal.Step) error { return in.removeTemperature(ctx) }}
}

func (in installer) foundTemperature(context.Context) (list []finding, err error) {
	state, err1 := in.pc.service(readerService)
	if state != "" {
		list = append(list, finding{text: "the service " + readerService + ", " + state})
	}
	version, err2 := in.pawnIO()
	if in.isPawnIOOurs(version) {
		list = append(list, finding{text: "the driver PawnIO " + version + ", which VPS Control has installed"})
	}
	files, err3 := findAll(in.temperatureDir())
	return append(list, files...), errors.Join(err1, err2, err3)
}

// removeTemperature works when a part is gone already. The note about PawnIO goes last, for another try after a failure.
func (in installer) removeTemperature(ctx context.Context) error {
	if err := errors.Join(in.pc.reader.remove(), in.pc.reader.board.Clear()); err != nil {
		return err // it still has the driver open
	}
	version, err := in.pawnIO()
	if err != nil {
		return err
	}
	if in.isPawnIOOurs(version) {
		if err := in.removePawnIO(ctx); err != nil {
			return err
		}
	}
	return patiently(func() error { return os.RemoveAll(in.temperatureDir()) })
}

func (in installer) removePawnIO(ctx context.Context) error {
	const byHand = "Remove PawnIO in Settings, Apps, then try again"
	program := filepath.Join(in.pc.programFiles, pawnioFolder, "uninstall.exe")
	code, err := in.pc.reader.run(ctx, program, "-uninstall", "-silent")
	if err != nil {
		return fmt.Errorf("Could not remove the driver PawnIO. %s (%w)", byHand, err)
	}
	for range 50 { // it can go on for a moment in another process, because it deletes itself
		if version, err := in.pawnIO(); err != nil || version == "" {
			return err
		}
		if err := sleep(ctx, tryAgainAfter/5); err != nil {
			return err
		}
	}
	return fmt.Errorf("The driver PawnIO is still there. Its own removal ended with code %d (0x%X). %s", code, uint32(code), byHand)
}

// renewReader lets the service run the program that has just come.
func (in installer) renewReader(ctx context.Context) error {
	if state, err := in.pc.service(readerService); err != nil || state == "" {
		return err
	}
	return in.pc.reader.restart(ctx)
}

// runThermometer is for Windows, which starts this program for it.
func (in installer) runThermometer() error {
	isService, err := svc.IsWindowsService()
	if err != nil {
		return err
	}
	if !isService {
		return errors.New("Only Windows starts this, as a service. To see the temperature, use the command temperature")
	}
	cpu := in.cpu()
	module := filepath.Join(in.temperatureDir(), cpu.Module())
	return svc.Run(readerService, updates{func(ctx context.Context, _ bool) error {
		return temperature.Watch(ctx, cpu, module, in.pc.reader.board)
	}})
}

// --- Windows and GitHub

func fetch(ctx context.Context, d download) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, d.url, nil)
	if err != nil {
		return nil, err
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return nil, fmt.Errorf("Could not download PawnIO: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Could not download PawnIO: %s answered with %d", request.URL.Host, response.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, d.size+1))
	if err != nil {
		return nil, fmt.Errorf("Could not download PawnIO: %w", err)
	}
	if sum := sha256.Sum256(raw); hex.EncodeToString(sum[:]) != d.sha256 {
		return nil, fmt.Errorf("%s is not the file that VPS Control knows, so it was not used", d.url)
	}
	return raw, nil
}

// checkSignature asks Windows, as it does itself before it starts a program with administrator rights. Which file it is, says the
// checksum. So it does not matter that nobody asks here whether the certificate was called back since.
func checkSignature(path string) error {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	file := windows.WinTrustFileInfo{FilePath: name}
	file.Size = uint32(unsafe.Sizeof(file))
	data := windows.WinTrustData{
		UIChoice: windows.WTD_UI_NONE, RevocationChecks: windows.WTD_REVOKE_NONE, UnionChoice: windows.WTD_CHOICE_FILE,
		FileOrCatalogOrBlobOrSgnrOrCert: unsafe.Pointer(&file), StateAction: windows.WTD_STATEACTION_VERIFY,
	}
	data.Size = uint32(unsafe.Sizeof(data))
	err = windows.WinVerifyTrustEx(windows.InvalidHWND, &windows.WINTRUST_ACTION_GENERIC_VERIFY_V2, &data)
	data.StateAction = windows.WTD_STATEACTION_CLOSE
	_ = windows.WinVerifyTrustEx(windows.InvalidHWND, &windows.WINTRUST_ACTION_GENERIC_VERIFY_V2, &data)
	return err
}

// runInstaller returns the exit code, because 3010 means that it worked and Windows has to restart.
func runInstaller(ctx context.Context, program string, args ...string) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.WaitDelay = endsWithin
	err := cmd.Run()
	var exit *exec.ExitError
	switch {
	case ctx.Err() != nil:
		return 0, fmt.Errorf("%s did not end: %w", filepath.Base(program), ctx.Err())
	case errors.As(err, &exit):
		return exit.ExitCode(), nil
	}
	return 0, err
}

// registerReader also brings one up to date that is there already.
func registerReader(program string) error {
	const command = "thermometer"
	manager, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer manager.Disconnect()
	config := mgr.Config{
		ServiceType: windows.SERVICE_WIN32_OWN_PROCESS, StartType: mgr.StartAutomatic, ErrorControl: mgr.ErrorNormal,
		ServiceStartName: "LocalSystem", DisplayName: "VPS Control Temperature",
		Description:    "Reads the temperature of the CPU for the dashboard of VPS Control, with the driver PawnIO. It does nothing else.",
		BinaryPathName: windows.ComposeCommandLine([]string{program, command}),
	}
	service, err := manager.OpenService(readerService)
	if err == nil {
		err = service.UpdateConfig(config)
	} else if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		service, err = manager.CreateService(readerService, program, config, command)
	}
	if service != nil {
		defer service.Close()
	}
	if err == nil {
		err = errors.Join(limitPrivileges(service.Handle),
			service.SetRecoveryActions([]mgr.RecoveryAction{{Type: mgr.ServiceRestart, Delay: time.Minute}}, 24*60*60),
			service.SetRecoveryActionsOnNonCrashFailures(true))
	}
	if err != nil {
		return fmt.Errorf("Could not register the service %s: %w", readerService, err)
	}
	return restartReader(context.Background())
}

// limitPrivileges takes away what LocalSystem may do beyond files, such as loading drivers or acting for other people. The driver
// wants an administrator or Windows itself, so an account with less is not enough.
func limitPrivileges(service windows.Handle) error {
	list, err := windows.UTF16FromString("SeChangeNotifyPrivilege") // everybody has this one
	if err != nil {
		return err
	}
	list = append(list, 0) // the end of the list
	info := struct{ privileges *uint16 }{&list[0]}
	return windows.ChangeServiceConfig2(service, windows.SERVICE_CONFIG_REQUIRED_PRIVILEGES_INFO, (*byte)(unsafe.Pointer(&info)))
}

func restartReader(ctx context.Context) error {
	_, err := withService(readerService, func(service *mgr.Service) error {
		if err := stopService(ctx, service, endsWithin); err != nil {
			return err
		}
		if err := service.Start(); err != nil && !errors.Is(err, windows.ERROR_SERVICE_ALREADY_RUNNING) {
			return err
		}
		return nil
	})
	return err
}

func removeReader() error { return removeOwnService(readerService, endsWithin) }
