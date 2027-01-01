package main

import (
	"context"
	"fmt"
	"maps"
	"path/filepath"
	"slices"

	"vps-control/internal/project"
	"vps-control/internal/reclaim"
)

// takeBack is one run of vps-control-reclaim.service. It is a program of its own, because it needs root, and because one
// that ends uses no memory between its runs.
func takeBack(ctx context.Context, dir string) error {
	found, err := project.New(project.Socket, nil).Look(ctx)
	if err != nil {
		return err
	}
	took, err := reclaim.New(filepath.Join(dir, "state.json")).Run(ctx, slices.Concat(found.Running, found.Functions))
	for _, name := range slices.Sorted(maps.Keys(took)) {
		fmt.Printf("%s gave back %d MB of files that it had not used lately\n", name, took[name]>>20)
	}
	return err
}
