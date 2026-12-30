package temperature

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The contract with the driver, from include/pawnio_um.h and PawnIOLib.cpp of PawnIO 2.2.0. This talks to the driver itself, so
// that no library of others runs inside a program with these rights.
const (
	device       = `\Device\PawnIO`
	loadModule   = 41394<<16 | 0x821<<2
	callModule   = 41394<<16 | 0x841<<2
	lengthOfName = 32
)

type driver struct {
	handle windows.Handle
	lock   windows.Handle // 0 for a CPU that needs none
}

// open gives the module to the driver, which only takes one that its makers have signed.
func open(module []byte, isShared bool) (d driver, err error) {
	name, err := windows.NewNTUnicodeString(device)
	if err != nil {
		return d, err
	}
	attributes := windows.OBJECT_ATTRIBUTES{ObjectName: name}
	attributes.Length = uint32(unsafe.Sizeof(attributes))
	var status windows.IO_STATUS_BLOCK
	err = windows.NtCreateFile(&d.handle, windows.GENERIC_READ|windows.GENERIC_WRITE|windows.SYNCHRONIZE, &attributes, &status, nil, 0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, windows.FILE_OPEN, windows.FILE_SYNCHRONOUS_IO_NONALERT, 0, 0)
	if err != nil {
		return driver{}, fmt.Errorf("The driver PawnIO does not answer: %w", err)
	}
	var got uint32
	if err := windows.DeviceIoControl(d.handle, loadModule, &module[0], uint32(len(module)), nil, 0, &got, nil); err != nil {
		d.close()
		return driver{}, fmt.Errorf("The driver PawnIO does not take the module for this CPU: %w", err)
	}
	if isShared {
		if d.lock, err = sharedLock(); err != nil {
			d.close()
			return driver{}, err
		}
	}
	return d, nil
}

func (d driver) close() {
	_ = windows.CloseHandle(d.handle)
	if d.lock != 0 {
		_ = windows.CloseHandle(d.lock)
	}
}

// sharedLock is what all programs for sensors use while they read this register of an AMD CPU: it takes two steps, and another
// program must not come in between.
func sharedLock() (windows.Handle, error) {
	rights, err := windows.SecurityDescriptorFromString("D:(A;;GA;;;SY)(A;;GA;;;BA)")
	if err != nil {
		return 0, err
	}
	name, err := windows.UTF16PtrFromString(`Global\Access_PCI`)
	if err != nil {
		return 0, err
	}
	attributes := windows.SecurityAttributes{SecurityDescriptor: rights}
	attributes.Length = uint32(unsafe.Sizeof(attributes))
	lock, err := windows.CreateMutex(&attributes, false, name)
	if lock != 0 { // it says ERROR_ALREADY_EXISTS when another program has made it
		return lock, nil
	}
	return 0, err
}

func (d driver) ask(function string, register uint64) (uint64, error) {
	if d.lock != 0 {
		event, err := windows.WaitForSingleObject(d.lock, uint32(time.Second.Milliseconds()))
		if event != windows.WAIT_OBJECT_0 && event != windows.WAIT_ABANDONED {
			return 0, errors.Join(errors.New("Another program for sensors does not let go of the CPU"), err)
		}
		defer windows.ReleaseMutex(d.lock)
	}
	in := question(function, register)
	var out uint64
	var got uint32
	err := windows.DeviceIoControl(d.handle, callModule, &in[0], uint32(len(in)), (*byte)(unsafe.Pointer(&out)), uint32(unsafe.Sizeof(out)), &got, nil)
	if err == nil && got != uint32(unsafe.Sizeof(out)) {
		err = errors.New("it gave no number")
	}
	if err != nil {
		return 0, fmt.Errorf("The driver PawnIO could not read the CPU: %w", err)
	}
	return out, nil
}

// question is the name of the function, filled up with zeros, and then its numbers.
func question(function string, register uint64) (in [lengthOfName + 8]byte) {
	copy(in[:lengthOfName-1], function)
	*(*uint64)(unsafe.Pointer(&in[lengthOfName])) = register
	return in
}

// Watch puts a new reading on the board every few seconds until ctx ends. It takes nothing from anybody but the module, a file
// that only administrators can change.
func Watch(ctx context.Context, cpu CPU, module string, board Board) error {
	runtime.LockOSThread() // the lock belongs to a thread
	defer runtime.UnlockOSThread()
	useFirstCore()
	var now source
	return watch(ctx, board, func() (float64, error) {
		if now == nil {
			raw, err := os.ReadFile(module)
			if err != nil {
				return 0, err
			}
			if len(raw) == 0 {
				return 0, errors.New("The module for this CPU is empty")
			}
			if now, err = open(raw, cpu.isZen()); err != nil {
				now = nil
				return 0, err
			}
		}
		celsius, err := cpu.read(now.ask)
		if err != nil && !errors.Is(err, errNoReading) { // somebody may have installed the driver again
			now.close()
			now = nil
		}
		return celsius, err
	}, func() {
		if now != nil {
			now.close()
		}
	})
}

type source interface {
	ask(function string, register uint64) (uint64, error)
	close()
}

func watch(ctx context.Context, board Board, read func() (float64, error), end func()) error {
	defer end()
	for {
		r := Reading{}
		celsius, err := read()
		if err != nil {
			r.Problem = err.Error()
		} else {
			r.Celsius = celsius
		}
		r.At = Now()
		if err := board.write(r); err != nil {
			return fmt.Errorf("Could not write down the temperature: %w", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(every):
		}
	}
}

// useFirstCore makes both registers come from the same CPU in a computer that has two.
func useFirstCore() {
	kernel := windows.NewLazySystemDLL("kernel32.dll")
	_, _, _ = kernel.NewProc("SetThreadAffinityMask").Call(uintptr(windows.CurrentThread()), 1) // if it fails, any core will do
}
