package hostkey

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestMountedDrives(t *testing.T) {
	old := mounts
	defer func() { mounts = old }()
	mounts = filepath.Join(t.TempDir(), "mountinfo")
	check(t, os.WriteFile(mounts, []byte(`22 1 8:1 / / rw,relatime shared:1 - ext4 /dev/sda1 rw
23 22 0:5 / /proc rw - proc proc rw
36 22 8:17 / /media/me/MY\040STICK rw,nosuid shared:2 master:1 - vfat /dev/sdb1 rw
37 22 7:1 / /snap/core/1 ro - squashfs /dev/loop1 ro
38 22 0:50 / /mnt/nas rw - cifs //nas/share rw
39 22 8:17 / /media/me/MY\040STICK rw - vfat /dev/sdb1 rw
broken
`), 0o600))
	t.Chdir(t.TempDir())
	here, err := os.Getwd()
	check(t, err)
	if got := Spares(); !slices.Equal(got, []string{"/", "/media/me/MY STICK", here}) {
		t.Fatalf("%q", got)
	}
}
