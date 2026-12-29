//go:build !unix

package update

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
)

var errOnlyLinux = errors.New("The VPS can only be updated on Linux")

func lockFile(*os.File, bool) error                 { return errOnlyLinux }
func runAs(*exec.Cmd, uint32, uint32) error         { return errOnlyLinux }
func ownerOf(fs.FileInfo) (uid, gid int, err error) { return 0, 0, errOnlyLinux }
