package main

import "vps-control/internal/host"

type sensors struct{}

func newSensors() sensors { return sensors{} }

func (sensors) Read() (host.Machine, error) { return host.Machine{}, errNotYet }
