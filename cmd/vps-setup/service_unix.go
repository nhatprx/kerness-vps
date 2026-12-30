//go:build !windows

package main

import "context"

func (g guest) runService(context.Context, bool) error { return errNotYet }
