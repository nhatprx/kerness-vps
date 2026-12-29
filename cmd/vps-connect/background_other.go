//go:build !darwin && !windows

package main

import "errors"

var errUnsupported = errors.New("hệ điều hành này chưa hỗ trợ chạy ngầm, hãy chạy: vps-connect FILE_KHÓA.conf")

func startBackground(_, _, _ string) error { return errUnsupported }
func stopBackground() error                { return nil }
func forgetBackground() error              { return nil }
