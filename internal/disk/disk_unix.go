//go:build linux || darwin

package disk

import "syscall"

func Of(path string) (Space, error) {
	var disk syscall.Statfs_t
	err := syscall.Statfs(path, &disk)
	block := uint64(disk.Bsize)
	return Space{Used: (disk.Blocks - disk.Bfree) * block, Available: uint64(disk.Bavail) * block}, err
}

func Sync() error {
	syscall.Sync()
	return nil
}
