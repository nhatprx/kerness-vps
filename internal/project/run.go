package project

import (
	"context"
	"io"
)

// IsRunning says whether Run works for a project now.
func (m *Manager) IsRunning(ctx context.Context, name string) (bool, error) {
	i, err := m.own(ctx, name)
	return err == nil && i.Status == "Running", err
}

// Run runs a program inside a project, as root there. It has the limits and the network of the project, and what it
// answers is not to be trusted. Everybody on the VPS can read the arguments of a program, so a secret goes through in.
func (m *Manager) Run(ctx context.Context, name string, in io.Reader, out, log io.Writer, command ...string) error {
	isRunning, err := m.IsRunning(ctx, name)
	if err != nil {
		return err
	}
	if !isRunning {
		return ErrStopped
	}
	cmd := m.command(ctx, name, root, command...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = in, out, log
	return cmd.Run()
}
