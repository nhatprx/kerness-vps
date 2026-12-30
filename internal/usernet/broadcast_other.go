//go:build !unix

package usernet

import "syscall"

func noBroadcast(string, string, syscall.RawConn) error { return nil } // a VPS on Windows has another network card
