//go:build !linux && !darwin

package disk

import "errors"

var errNotHere = errors.New("This only works on Linux")

func Of(string) (Space, error) { return Space{}, errNotHere }
func Sync() error              { return errNotHere }
