package main

import "context"

func (in installer) mayBeWhole(context.Context) (machine, string) {
	return nil, noWhole + "This one runs Windows. Choose the virtual machine, or install Ubuntu on a PC of its own first."
}
