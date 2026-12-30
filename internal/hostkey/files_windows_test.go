package hostkey

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/windows"

	"vps-control/internal/elevate"
	"vps-control/internal/host"
)

var entry = regexp.MustCompile(`\(A;[^;]*;([^;]*);;;([^)]*)\)`)

// whoMay checks that nobody else has rights to a file, and that it takes none from its folder.
func whoMay(t *testing.T, path string, more map[string]string) {
	t.Helper()
	security, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Error(err)
		return
	}
	text := security.String()
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Error(err)
		return
	}
	want := map[string]string{"SY": "FA", "BA": "FA", user.User.Sid.String(): "FA"}
	for who, may := range more {
		want[who] = may
	}
	got := map[string]string{}
	for _, m := range entry.FindAllStringSubmatch(text, -1) {
		who := m[2]
		if who == "LA" { // how Windows writes the account Administrator, as which the tests run at GitHub
			who = user.User.Sid.String()
		}
		got[who] = m[1]
	}
	if !elevate.IsNeeded() && got[user.User.Sid.String()] == "" { // an administrator needs no entry of his own
		delete(want, user.User.Sid.String())
	}
	for who, may := range got {
		if want[who] != may {
			t.Errorf("%s: %s has the rights %s in %s", path, who, may, text)
		}
	}
	if !strings.HasPrefix(text, "D:P") || len(got) != len(want) {
		t.Errorf("%s: %s", path, text)
	}
}

func onlyAdministrators(t *testing.T, path string) { t.Helper(); whoMay(t, path, nil) }
func onlyMe(t *testing.T, path string)             { t.Helper(); whoMay(t, path, nil) }

// 0x130089 is to read and to delete.
func onlyAgent(t *testing.T, path string) {
	t.Helper()
	whoMay(t, path, map[string]string{elevate.ServiceSID(agentService): "0x130089"})
}

func special(t *testing.T, place string) []string {
	places := []string{`\\localhost\` + strings.Replace(place, ":", "$", 1), `\\?\` + place, `\\.\` + place, "."}
	// A junction needs no rights, so somebody could put one where the file should be.
	folder := t.TempDir()
	if err := exec.Command("cmd", "/c", "mklink", "/J", filepath.Join(folder, SpareName), place).Run(); err != nil {
		t.Error(err)
	}
	return append(places, folder)
}

func TestSealed(t *testing.T) {
	s := newStore(t)
	made(t, s)
	if strings.Contains(read(t, s.own(keyFile)), "PRIVATE KEY") {
		t.Fatal("the key is not sealed")
	}
	sealed := []byte(read(t, s.own(keyFile)))
	// Another administrator has to be able to open it too, and so has the updater. Windows notes that in the seal.
	if sealed[40]&windows.CRYPTPROTECT_LOCAL_MACHINE == 0 {
		t.Fatal("sealed only for this person")
	}
	sealed[len(sealed)-1] ^= 1
	if _, err := unseal(sealed); err == nil {
		t.Fatal("opened after a change")
	}
}

func TestAnswerIsForAgent(t *testing.T) {
	s, _ := ready(t)
	check(t, s.place(host.Order{}))
	whoMay(t, s.ofAgent(host.AnswerFile), map[string]string{elevate.ServiceSID(agentService): "0x12019f"})
	check(t, s.removeOrders())
}

// A drive without a disk must neither wait nor open a window.
func TestDriveThatIsNotThere(t *testing.T) {
	s := newStore(t)
	s.tell(t, host.Owner{HostKey: made(t, s)})
	check(t, os.Remove(s.own(keyFile)))
	free := ""
	for letter := 'Z'; letter > 'C'; letter-- {
		if root := string(letter) + `:\`; !slices.Contains(Spares(), root) {
			free = root
			break
		}
	}
	if isLocal(free) {
		t.Fatalf("%s is no drive", free)
	}
	if err := s.SaveSpare(free + SpareName); err == nil {
		t.Fatal("saved on no drive")
	}
	quiet()
	mode := windows.SetErrorMode(0)
	windows.SetErrorMode(mode)
	if mode&windows.SEM_FAILCRITICALERRORS == 0 {
		t.Fatal("Windows may open a window")
	}
}
