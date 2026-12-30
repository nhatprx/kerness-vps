package main

import "context"

func (g guest) mayBeWhole(context.Context) (machine, string) {
	return nil, noWhole + "This one runs macOS. Choose the virtual machine, or install Ubuntu on a PC of its own first."
}
