package main

import (
	"bytes"
	"context"
	"log"
	"time"

	"vps-control/internal/project"
)

const (
	readyAfter = 2 * time.Minute // a VPS that has just started has more important things to do
	readyEvery = 6 * time.Hour
	readyTail  = 2000 // bytes of the log that say why it failed
)

// keepReady has the machines made that new instances are copied from. Without them projects only take longer, so a failure
// draws no attention.
func keepReady(ctx context.Context, projects *project.Manager) {
	for pause := readyAfter; ; pause = readyEvery {
		select {
		case <-ctx.Done():
			return
		case <-time.After(pause):
		}
		var said bytes.Buffer
		if err := projects.KeepReady(ctx, &said); err != nil && ctx.Err() == nil {
			log.Printf("The machine that new instances are copied from is not ready: %v\n%s", err, said.Bytes()[max(0, said.Len()-readyTail):])
		}
	}
}
