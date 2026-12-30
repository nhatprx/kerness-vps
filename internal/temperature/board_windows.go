package temperature

import (
	"encoding/json"
	"errors"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// Board is the key in the registry on which the newest reading is. It is only in memory: nothing is written to the disk every
// few seconds, and after a restart no old number is there.
type Board struct {
	Root   registry.Key
	Path   string
	Rights string // of a new key, or "" for those of the key above
}

// Public can be read by everybody, also by VPS Agent, which has few rights. Only administrators and Windows itself write there.
var Public = Board{registry.LOCAL_MACHINE, `SOFTWARE\VPS Control Temperature`, "D:P(A;;KA;;;SY)(A;;KA;;;BA)(A;;KR;;;WD)"}

// Reading is either a temperature or the reason why there is none.
type Reading struct {
	At      int64   `json:"at"` // milliseconds since Windows started, so nothing goes wrong when somebody sets the clock
	Celsius float64 `json:"celsius,omitempty"`
	Problem string  `json:"problem,omitempty"`
}

const (
	valueName = "Reading"
	every     = 5 * time.Second
	tooOld    = 4 * every
)

// Now is the time as Reading has it.
func Now() int64 { return windows.DurationSinceBoot().Milliseconds() }

var procRegCreateKeyEx = windows.NewLazySystemDLL("advapi32.dll").NewProc("RegCreateKeyExW")

func (b Board) create() (registry.Key, error) {
	path, err := windows.UTF16PtrFromString(b.Path)
	if err != nil {
		return 0, err
	}
	var attributes *windows.SecurityAttributes
	if b.Rights != "" {
		rights, err := windows.SecurityDescriptorFromString(b.Rights)
		if err != nil {
			return 0, err
		}
		attributes = &windows.SecurityAttributes{SecurityDescriptor: rights}
		attributes.Length = uint32(unsafe.Sizeof(*attributes))
	}
	const inMemory = 1 // REG_OPTION_VOLATILE, which the package registry does not know
	var key registry.Key
	code, _, _ := procRegCreateKeyEx.Call(uintptr(b.Root), uintptr(unsafe.Pointer(path)), 0, 0, inMemory, registry.SET_VALUE,
		uintptr(unsafe.Pointer(attributes)), uintptr(unsafe.Pointer(&key)), 0)
	if code != 0 {
		return 0, windows.Errno(code)
	}
	return key, nil
}

func (b Board) write(r Reading) error {
	raw, err := json.Marshal(r)
	if err != nil {
		return err
	}
	key, err := b.create()
	if err != nil {
		return err
	}
	defer key.Close()
	return key.SetStringValue(valueName, string(raw)) // one value, so nobody ever reads half of it
}

// Latest is what the service has read last. ok is false when there is nothing, or when it is old because the service has stopped.
func (b Board) Latest() (r Reading, ok bool) {
	key, err := registry.OpenKey(b.Root, b.Path, registry.QUERY_VALUE)
	if err != nil {
		return r, false
	}
	defer key.Close()
	text, _, err := key.GetStringValue(valueName)
	if err != nil || json.Unmarshal([]byte(text), &r) != nil {
		return Reading{}, false
	}
	if age := Now() - r.At; age < 0 || age > tooOld.Milliseconds() {
		return Reading{}, false
	}
	if r.Problem == "" {
		if _, err := believable(r.Celsius); err != nil {
			return Reading{}, false
		}
	}
	return r, true
}

// Clear takes the key away.
func (b Board) Clear() error {
	if err := registry.DeleteKey(b.Root, b.Path); !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	return nil
}

// FindCPU reads what Windows wrote down about the first processor when it started.
func FindCPU(value func(path, name string) (string, error)) CPU {
	const path = `HARDWARE\DESCRIPTION\System\CentralProcessor\0`
	text := func(name string) string { text, _ := value(path, name); return text }
	return ParseCPU(text("VendorIdentifier"), text("Identifier"), text("ProcessorNameString"))
}

// ThisCPU is the one of this computer.
func ThisCPU() CPU {
	return FindCPU(func(path, name string) (string, error) {
		key, err := registry.OpenKey(registry.LOCAL_MACHINE, path, registry.QUERY_VALUE)
		if err != nil {
			return "", err
		}
		defer key.Close()
		text, _, err := key.GetStringValue(name)
		return text, err
	})
}
