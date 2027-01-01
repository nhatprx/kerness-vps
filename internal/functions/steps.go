package functions

import (
	"archive/tar"
	"bytes"
	"context"
	"embed"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"vps-control/internal/project"
)

// Machine is where the functions of a person are, and where their code is built: never on the VPS itself.
type Machine interface {
	EnsureFunctions(ctx context.Context, person string, limits project.Limits, log io.Writer) (isNew bool, err error)
	DeleteFunctions(ctx context.Context, person string) error
	RunInFunctions(ctx context.Context, person string, in io.Reader, out, log io.Writer, command ...string) error
	SetFunctionDoors(ctx context.Context, person string, doors []project.Door) error
	PeopleWithFunctions(ctx context.Context) ([]string, error)
	CleanFunctionBuilds(ctx context.Context) error
	Build(ctx context.Context, b project.Build) error
}

// script does the work in the machine.
//
//go:embed step.sh
var script string

//go:embed run.mjs run.py
var runners embed.FS

const (
	quickly    = time.Minute
	codeWithin = 5 * time.Minute
	// A check may take as long as a call, and the unit has at least 30 seconds.
	checkWithin = 6 * time.Minute
	maxAnswer   = 4 << 20 // of a step. A function can print anything
)

// What the exit codes of the script mean.
var exits = map[int]string{
	81:  "The disk for functions is full. Delete one, or ask the owner of the VPS for more",
	82:  "The code could not be unpacked. See the log",
	83:  "The code of this version is not stored any more. Deploy again",
	84:  "The code has no file with this name. Look at the settings of the function",
	85:  "The function needs more memory than it may have, already at its start",
	86:  "The function takes too long to start",
	87:  "The function does not start. See the log",
	88:  "The function did not answer in time",
	89:  "The answer is too large to show",
	90:  "The function ended without an answer. See its output",
	124: "This took too long",
	137: "This took too long, or the machine for functions ran out of memory",
}

// steps runs the script in the machine of a person.
type steps struct {
	machine Machine
	person  string
	log     io.Writer
}

func (s steps) run(ctx context.Context, within time.Duration, in io.Reader, step string, args ...string) (string, error) {
	// The limit counts inside too: a step there does not end with the program that has started it.
	seconds := strconv.Itoa(int(within.Seconds()))
	ctx, cancel := context.WithTimeoutCause(ctx, within+30*time.Second, project.InputError(exits[124]))
	defer cancel()
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	out := &answer{stop: stop}
	if in == nil {
		in = strings.NewReader("")
	}
	command := append([]string{"timeout", "-k", "15", seconds, "sh", "-c", script, "step.sh", step}, args...)
	err := s.machine.RunInFunctions(ctx, s.person, in, out, s.log, command...)
	var exit interface{ ExitCode() int }
	switch {
	case err == nil:
		return out.text.String(), nil
	case ctx.Err() != nil:
		return "", context.Cause(ctx)
	case errors.As(err, &exit):
		if text := exits[exit.ExitCode()]; text != "" {
			return "", project.InputError(text) // about the function and not the VPS, so its person may read it
		}
		return "", fmt.Errorf("The step %q ended with exit code %d", step, exit.ExitCode())
	}
	return "", err
}

type answer struct {
	text bytes.Buffer
	stop context.CancelCauseFunc
}

func (a *answer) Write(p []byte) (int, error) {
	if a.text.Len()+len(p) > maxAnswer {
		err := errors.New("The machine for functions answered with too much data")
		a.stop(err)
		return 0, err
	}
	return a.text.Write(p)
}

func (s steps) setUp(ctx context.Context) error {
	files := map[string]string{}
	for _, name := range []string{"run.mjs", "run.py"} {
		raw, err := runners.ReadFile(name)
		if err != nil {
			return err
		}
		files[name] = string(raw)
	}
	in, err := pack(files)
	if err != nil {
		return err
	}
	_, err = s.run(ctx, quickly, in, "setup")
	return err
}

// state says which version of each function the machine has.
func (s steps) state(ctx context.Context) (map[string]int, error) {
	text, err := s.run(ctx, quickly, nil, "state")
	versions := map[string]int{}
	for line := range strings.Lines(text) {
		if name, number, ok := strings.Cut(strings.TrimSpace(line), " "); ok {
			versions[name], _ = strconv.Atoi(number)
		}
	}
	return versions, err
}

// words are what the steps check and live need.
func (f function) words(d Deployment) []string {
	words := []string{f.Name, strconv.Itoa(d.Number), string(d.Runtime), d.Entry}
	for _, n := range []int{f.MemoryMB, f.Timeout, f.Concurrency, idleSeconds, f.Port} {
		words = append(words, strconv.Itoa(n))
	}
	return words
}

// pack makes a tar file, with folders where the names have them.
func pack(files map[string]string) (*bytes.Buffer, error) {
	b := &bytes.Buffer{}
	w := tar.NewWriter(b)
	for name, text := range files {
		if err := w.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(text))}); err != nil {
			return nil, err
		}
		if _, err := io.WriteString(w, text); err != nil {
			return nil, err
		}
	}
	return b, w.Close()
}
