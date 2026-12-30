package main

import "context"

func (h host) mayBeWhole(context.Context) (machine, string) {
	return nil, noWholeMac
}
