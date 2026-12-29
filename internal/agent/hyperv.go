package agent

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"vps-control/internal/host"
)

// Script is all the PowerShell that the agent ever runs. The installer puts it where only administrators can change it.
//
//go:embed hyperv.ps1
var Script []byte

// startupGB is what the VPS boots with, when its range allows it.
const startupGB = 4

// HyperV controls one virtual machine through the script.
type HyperV struct {
	PowerShell string // path of powershell.exe
	Script     string // path of hyperv.ps1
	VMName     string
}

type scriptRequest struct {
	Action    string `json:"action"` // list, status, configure, join, switch
	VMName    string `json:"vmName,omitempty"`
	CPU       int    `json:"cpu,omitempty"`
	MinGB     int    `json:"minGB,omitempty"`
	StartupGB int    `json:"startupGB,omitempty"`
	MaxGB     int    `json:"maxGB,omitempty"`
	Restart   bool   `json:"restart,omitempty"`
	Switch    string `json:"switch,omitempty"`
}

func (h HyperV) run(ctx context.Context, r scriptRequest, into any) error {
	return RunScript(ctx, h.PowerShell, h.Script, r, into)
}

// RunScript runs a PowerShell script that takes one JSON request and gives one JSON answer.
// The request goes over as data, in the environment. It never becomes part of a command.
func RunScript(ctx context.Context, powerShell, script string, r, into any) error {
	raw, err := json.Marshal(r)
	if err != nil {
		return err
	}
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, powerShell, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", script)
	cmd.Env = append(os.Environ(), "VPS_AGENT_REQUEST="+string(raw))
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("Could not run PowerShell: %w %s", err, strings.TrimSpace(stderr.String()))
	}
	var answer struct {
		Error  string          `json:"error"`
		Result json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &answer); err != nil {
		return fmt.Errorf("Hyper-V gave an answer that is not valid: %w", err)
	}
	if answer.Error != "" {
		return errors.New("Windows: " + answer.Error)
	}
	if into == nil {
		return nil
	}
	return json.Unmarshal(answer.Result, into)
}

const statusWithin = time.Minute

// VMs lists the names of all virtual machines, for the installer.
func (h HyperV) VMs(ctx context.Context) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, statusWithin)
	defer cancel()
	var names []string
	return names, h.run(ctx, scriptRequest{Action: "list"}, &names)
}

// JoinHomeNetwork puts the VPS next to the other computers at home. undo puts it back where it was,
// and is nil when the VPS was there already. Only installers use this: the VPS cannot ask for it.
func (h HyperV) JoinHomeNetwork(ctx context.Context) (undo func() error, err error) {
	var before string
	if err := h.run(ctx, scriptRequest{Action: "join", VMName: h.VMName}, &before); err != nil || before == "" {
		return nil, err
	}
	return func() error {
		return h.run(ctx, scriptRequest{Action: "switch", VMName: h.VMName, Switch: before}, nil)
	}, nil
}

func (h HyperV) Status(ctx context.Context) (host.Status, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, statusWithin)
	defer cancel()
	var s struct {
		host.Status
		State string `json:"state"`
	}
	err := h.run(ctx, scriptRequest{Action: "status", VMName: h.VMName}, &s)
	return s.Status, s.State != "Off", err
}

// Configure sets no deadline of its own: stopping the script halfway could leave the VPS off.
func (h HyperV) Configure(ctx context.Context, c host.Config, restart bool) error {
	return h.run(context.WithoutCancel(ctx), scriptRequest{
		Action: "configure", VMName: h.VMName, CPU: c.CPU, MinGB: c.MinGB, StartupGB: min(max(startupGB, c.MinGB), c.MaxGB), MaxGB: c.MaxGB, Restart: restart,
	}, nil)
}
