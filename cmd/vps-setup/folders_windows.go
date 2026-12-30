package main

import (
	"cmp"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"vps-control/internal/setup"
)

// folders knows which folders called "VPS Control" are from this program: the one of setup, and one for VPSs on each other
// drive. Everybody can make a folder there. And Windows keeps the owner of a folder that somebody renames, so one that
// belongs to administrators can still be from somebody else, with everything in it. So each has a file with a secret,
// which only administrators can read, and the registry has the hash of it, which only they can write.
type folders struct {
	machine hive
	held    map[string]windows.Handle // nobody can rename or delete these during a command
}

const (
	originKey  = `SOFTWARE\VPS Control` // a value for each folder: the hash, and where the folder is
	originFile = "origin"
)

func notMadeHere(path string) error {
	why := fmt.Sprintf("This setup did not make the folder %s, so it uses nothing in it. ", path)
	if disks := disksIn(path); len(disks) > 0 {
		return errors.New(why + holdsDisks(disks))
	}
	return errors.New(why + "Look into it, then rename or delete it, and try again")
}

// disksIn are the disks of VPSs in a folder that is not ours. Nothing may advise to delete these without a warning.
func disksIn(home string) []string {
	disks, _ := filepath.Glob(filepath.Join(literal(home), "*", setup.DiskFile)) // the pattern is fine
	return disks
}

func holdsDisks(disks []string) string {
	return "Do not delete it: there is the disk of a VPS in it, " + strings.Join(disks, ", ") + ". Is it yours? Then first copy your data out of that VPS, and delete its machine in Hyper-V Manager"
}

// own makes the folder, or makes certain that the one that is there is ours and that nobody else can change something in it.
func (f folders) own(path string) error {
	if _, isHeld := f.held[path]; isHeld {
		return nil
	}
	rights, err := windows.SecurityDescriptorFromString("D:P" + private())
	if err != nil {
		return err
	}
	f.removeLeftover(path)
	handle, err := makeFolder(path, rights)
	if err == nil {
		err = f.sign(path)
	} else if errors.Is(err, windows.STATUS_OBJECT_NAME_COLLISION) {
		handle, err = f.openOwn(path, rights)
	}
	if err != nil {
		if handle != 0 {
			windows.CloseHandle(handle)
		}
		return err
	}
	f.held[path] = handle
	return nil
}

// letGo comes at the end of each command. Without it, a window that waits for Enter would keep a removal in another one from
// deleting the folder.
func (f folders) letGo() {
	for path, handle := range f.held {
		windows.CloseHandle(handle)
		delete(f.held, path)
	}
}

// makeFolder does it in one step, so that the handle is that of the new folder and of no other.
func makeFolder(path string, rights *windows.SECURITY_DESCRIPTOR) (handle windows.Handle, err error) {
	name, err := windows.NewNTUnicodeString(`\??\` + path)
	if err != nil {
		return 0, err
	}
	attributes := windows.OBJECT_ATTRIBUTES{ObjectName: name, Attributes: windows.OBJ_CASE_INSENSITIVE, SecurityDescriptor: rights}
	attributes.Length = uint32(unsafe.Sizeof(attributes))
	err = windows.NtCreateFile(&handle, holdsFolder|windows.SYNCHRONIZE, &attributes, &windows.IO_STATUS_BLOCK{}, nil, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE,
		windows.FILE_CREATE, windows.FILE_DIRECTORY_FILE|windows.FILE_SYNCHRONOUS_IO_NONALERT, 0, 0)
	if err != nil {
		return 0, &os.PathError{Op: "mkdir", Path: path, Err: err}
	}
	return handle, nil
}

// holdsFolder is the access that others have to share. Without a right to the content, Windows would let them rename the folder.
const holdsFolder = windows.READ_CONTROL | windows.FILE_READ_ATTRIBUTES | windows.FILE_LIST_DIRECTORY

func (f folders) openOwn(path string, rights *windows.SECURITY_DESCRIPTOR) (handle windows.Handle, err error) {
	handle, is, err := openItem(path, holdsFolder|windows.WRITE_DAC, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE)
	if err != nil {
		return 0, errors.Join(notMadeHere(path), err)
	}
	defer func(opened windows.Handle) {
		if err != nil {
			windows.CloseHandle(opened)
		}
	}(handle)
	isOurs, err := f.isProven(path, is)
	if err != nil {
		return 0, errors.Join(notMadeHere(path), err)
	}
	if !isOurs {
		return 0, notMadeHere(path)
	}
	if err := f.note(path); err != nil {
		return 0, err
	}
	// Somebody can have changed the rights since, and Explorer does that when an administrator looks into the folder.
	list, _, err := rights.DACL()
	if err != nil {
		return 0, err
	}
	if err := windows.SetSecurityInfo(handle, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, list, nil); err != nil {
		return 0, err
	}
	return handle, checkContents(path, true)
}

// isOurs is false for a folder that somebody else has prepared. this is the folder that the answer is about, because there
// can be another one at that path a moment later.
func (f folders) isOurs(path string) (this os.FileInfo, isOurs bool, err error) {
	handle, is, err := openItem(path, holdsFolder, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE)
	if err != nil {
		return nil, false, err
	}
	folder := os.NewFile(uintptr(handle), path)
	defer folder.Close()
	if this, err = folder.Stat(); err != nil {
		return nil, false, err
	}
	if isOurs, err = f.isProven(path, is); isOurs || err != nil {
		return this, isOurs, err
	}
	isOurs, err = isLeftover(path, is)
	return this, isOurs, err
}

// isLeftover is for a folder in which nothing is, or only a secret that the registry does not know: the power went while it
// was made, or a removal was cut off. Nothing in it is ever used.
func isLeftover(path string, is item) (bool, error) {
	if !is.isFolder || !isTrusted(is.owner) {
		return false, nil
	}
	entries, err := os.ReadDir(path)
	return err == nil && !slices.ContainsFunc(entries, func(e os.DirEntry) bool { return !isOrigin(e.Name()) || !e.Type().IsRegular() }), err
}

func (f folders) removeLeftover(path string) {
	if isInUse(path) != nil {
		return // another program can be making it right now
	}
	handle, is, err := openItem(path, holdsFolder, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE)
	if err != nil {
		return // own says why
	}
	isOurs, err1 := f.isProven(path, is)
	isLeft, err2 := isLeftover(path, is)
	if isOurs || !isLeft || err1 != nil || err2 != nil {
		windows.CloseHandle(handle)
		return
	}
	if root, err := os.OpenRoot(path); err == nil {
		_, _ = root.Remove(originFile), root.Remove(originFile+newFile)
		root.Close()
	}
	windows.CloseHandle(handle)
	if name, err := windows.UTF16PtrFromString(path); err == nil {
		_ = windows.RemoveDirectory(name) // works only when it is empty
	}
}

// isProven is for while there is a handle that holds the folder.
func (f folders) isProven(path string, is item) (bool, error) {
	if !is.isFolder || !isTrusted(is.owner) {
		return false, nil
	}
	name, err := hashOfOrigin(path)
	if err != nil || name == "" {
		return false, err
	}
	where, err := f.machine.value(originKey, name)
	return where != "" && err == nil, err
}

// hashOfOrigin is "" without a secret. It follows no link out of the folder, because that could lead to the secret of a real one.
func hashOfOrigin(path string) (string, error) {
	root, err := os.OpenRoot(path)
	if err != nil {
		return "", err
	}
	defer root.Close()
	file, err := root.Open(originFile)
	if errors.Is(err, fs.ErrPermission) {
		return "", err
	}
	if err != nil {
		return "", nil
	}
	defer file.Close()
	secret, err := io.ReadAll(io.LimitReader(file, 100))
	if err != nil || len(secret) == 0 {
		return "", err
	}
	return hashOf(string(secret)), nil
}

func hashOf(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

// sign is for a new folder. The registry is first, and on the disk before anything else is in the folder. When the power goes
// in between, the folder is a leftover, and not one of somebody else.
func (f folders) sign(path string) error {
	secret := rand.Text()
	if err := f.noteAs(hashOf(secret), path); err != nil {
		return err
	}
	return replaceFile(filepath.Join(path, originFile), []byte(secret))
}

// note is for a folder that has its secret. The drive can have another letter since.
func (f folders) note(path string) error {
	name, err := hashOfOrigin(path)
	if err != nil {
		return err
	}
	if where, err := f.machine.value(originKey, name); err != nil || where == path {
		return err
	}
	return f.noteAs(name, path)
}

func (f folders) noteAs(name, path string) error {
	key, _, err := registry.CreateKey(f.machine.key, f.machine.path+originKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer key.Close()
	return errors.Join(key.SetStringValue(name, path), flushKey(key),
		f.machine.forgetFolders(func(hash, known string) bool { return hash != name && strings.EqualFold(known, path) }))
}

var regFlushKey = windows.NewLazySystemDLL("advapi32.dll").NewProc("RegFlushKey")

// flushKey writes it to the disk now. Windows does that some seconds later, and a power cut can come before.
var flushKey = func(key registry.Key) error {
	if code, _, _ := regFlushKey.Call(uintptr(key)); code != 0 {
		return windows.Errno(code)
	}
	return nil
}

func (h hive) foldersNoted() (paths []string, err error) {
	key, err := h.open(originKey, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer key.Close()
	names, err := key.ReadValueNames(-1)
	for _, name := range names {
		path, _, e := key.GetStringValue(name)
		paths, err = append(paths, path), cmp.Or(err, e)
	}
	return paths, err
}

// forgetFolders takes folders out of the registry, and with the last one all of it.
func (h hive) forgetFolders(isGone func(hash, path string) bool) error {
	key, err := h.open(originKey, registry.QUERY_VALUE|registry.SET_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer key.Close()
	names, err := key.ReadValueNames(-1)
	if err != nil {
		return err
	}
	left := 0
	for _, name := range names {
		path, _, err := key.GetStringValue(name)
		if err != nil || !isGone(name, path) {
			left++
		} else if err := key.DeleteValue(name); err != nil {
			return err
		}
	}
	if left > 0 {
		return nil
	}
	return registry.DeleteKey(h.key, h.path+originKey)
}

// removeHome deletes in.dir or a folder for VPSs on another drive when nothing is left in it but the secret and own.
func (in installer) removeHome(home string, own ...string) error {
	if !exists(home) {
		return nil
	}
	return patiently(func() error {
		entries, err := os.ReadDir(home)
		if err != nil {
			return err
		}
		var goes []string
		hasMore := false
		for _, e := range entries {
			if path := filepath.Join(home, e.Name()); isOrigin(e.Name()) || slices.Contains(own, e.Name()) {
				goes = append(goes, path)
			} else {
				hasMore = true
			}
		}
		if hasMore { // the secret stays too, so that a new installation can use the folder
			goes = slices.DeleteFunc(goes, func(path string) bool { return isOrigin(filepath.Base(path)) })
			return in.deleteFrom(home, goes)
		}
		// This is first, because without its secret a folder that stays would not be ours any more.
		if err = isInUse(home); err == nil {
			err = in.deleteFrom(home, goes)
		}
		if err == nil {
			err = os.Remove(home)
		}
		if errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
			return fmt.Errorf("Something still uses the folder %s. Perhaps another window of VPS Control is open. Close it, then run this again", home)
		}
		return err
	})
}

func (in installer) deleteFrom(home string, paths []string) error {
	if len(paths) == 0 {
		return nil
	}
	root, err := in.openOurs(home)
	if err != nil {
		return err
	}
	defer root.Close()
	return deleteIn(root, paths...)
}

// isInUse is an error when a program holds the folder, see own.
func isInUse(folder string) error {
	handle, _, err := openItem(folder, windows.DELETE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE)
	if err == nil {
		windows.CloseHandle(handle)
	}
	return err
}

// isGone is also true when another folder is there now.
func (in installer) isGone(folder string) bool { return !exists(folder) || in.isForeign(folder) }

func isOrigin(name string) bool { return strings.TrimSuffix(name, newFile) == originFile }

// --- Who may change something

// item is a file or a folder.
type item struct {
	isFolder  bool // and no link
	isLink    bool
	owner     *windows.SID
	isPrivate bool // only administrators and Windows itself may change it
}

// openItem follows no link.
func openItem(path string, access, share uint32) (handle windows.Handle, is item, err error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, is, err
	}
	handle, err = windows.CreateFile(name, access|windows.READ_CONTROL|windows.FILE_READ_ATTRIBUTES, share, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return 0, is, &os.PathError{Op: "open", Path: path, Err: err}
	}
	defer func(opened windows.Handle) {
		if err != nil {
			windows.CloseHandle(opened)
		}
	}(handle)
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &info); err != nil {
		return 0, is, err
	}
	is.isLink = info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0
	is.isFolder = !is.isLink && info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0
	security, err := windows.GetSecurityInfo(handle, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return 0, is, err
	}
	if is.owner, _, err = security.Owner(); err != nil {
		return 0, is, err
	}
	if is.isPrivate, err = isPrivate(security); err != nil {
		return 0, is, err
	}
	is.isPrivate = is.isPrivate && isTrusted(is.owner) // an owner can always change the rights
	return handle, is, nil
}

// private are the rights for a folder and all that comes into it: everything, for administrators and Windows itself only.
func private() string {
	rights := "(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"
	if me := newFilesAreOf(); me != nil && !me.IsWellKnown(windows.WinBuiltinAdministratorsSid) {
		rights += "(A;OICI;FA;;;" + me.String() + ")"
	}
	return rights
}

// newFilesAreOf is who owns the files that this program makes. With administrator rights these are all administrators, but
// Windows can be set up so that it is only the person.
var newFilesAreOf = sync.OnceValue(func() *windows.SID {
	raw := make([]byte, 100) // a TOKEN_OWNER, which is a pointer to the SID behind it
	var size uint32
	if windows.GetTokenInformation(windows.GetCurrentProcessToken(), windows.TokenOwner, &raw[0], uint32(len(raw)), &size) != nil {
		return nil
	}
	owner, _ := (*(**windows.SID)(unsafe.Pointer(&raw[0]))).Copy()
	return owner
})

func isTrusted(sid *windows.SID) bool {
	me := newFilesAreOf()
	return sid.IsWellKnown(windows.WinBuiltinAdministratorsSid) || sid.IsWellKnown(windows.WinLocalSystemSid) || me != nil && sid.Equals(me)
}

// changes are the rights to change something, or to give oneself that right.
const changes = windows.FILE_WRITE_DATA | windows.FILE_APPEND_DATA | windows.FILE_WRITE_EA | fileDeleteChild | windows.DELETE | windows.WRITE_DAC | windows.WRITE_OWNER |
	windows.GENERIC_WRITE | windows.GENERIC_ALL

const fileDeleteChild = 0x40

func isPrivate(security *windows.SECURITY_DESCRIPTOR) (bool, error) {
	list, _, err := security.DACL()
	if errors.Is(err, windows.ERROR_OBJECT_NOT_FOUND) || err == nil && list == nil { // without a list, everybody may do everything
		return false, nil
	}
	if err != nil {
		return false, err
	}
	for i := range uint32(list.AceCount) {
		var entry *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(list, i, &entry); err != nil {
			return false, err
		}
		if entry.Header.AceType == windows.ACCESS_DENIED_ACE_TYPE {
			continue
		}
		if entry.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE { // nothing of ours has these
			return false, nil
		}
		// S-1-5-83-... are the virtual machines. Hyper-V gives them rights by itself.
		who := (*windows.SID)(unsafe.Pointer(&entry.SidStart))
		if entry.Mask&changes != 0 && !isTrusted(who) && !strings.HasPrefix(who.String(), "S-1-5-83-") {
			return false, nil
		}
	}
	return true, nil
}

// checkContents looks for what somebody could put into the folder while others had rights to it. He still owns that, or it still
// has the rights that he gave it.
func checkContents(folder string, isHome bool) error {
	entries, err := os.ReadDir(folder)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		path := filepath.Join(folder, entry.Name())
		// Hyper-V has given rights in the folder of a VPS, and nothing out of there runs on this PC.
		isVPS := isHome && !isPart(entry.Name()) && entry.IsDir() && isVPSFolder(path)
		handle, is, err := openItem(path, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE)
		if errors.Is(err, fs.ErrNotExist) {
			continue // for a moment only, such as a file of the updater
		}
		if err != nil {
			return err
		}
		windows.CloseHandle(handle)
		if is.isLink || !isTrusted(is.owner) || !is.isPrivate && !isVPS {
			return fmt.Errorf("Somebody without administrator rights can have changed %s, so setup uses nothing in this folder. If you know what it is, move it away or take away the rights to it, then try again", path)
		}
		if is.isFolder && !isVPS {
			if err := checkContents(path, false); err != nil {
				return err
			}
		}
	}
	return nil
}
