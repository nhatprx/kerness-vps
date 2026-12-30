package main

import "context"

func (g guest) mayBeWhole(context.Context) (machine, string) {
	return nil, noWholeMac
}
