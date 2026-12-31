package apps

import (
	"bytes"
	"cmp"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"vps-control/internal/project"
)

// Machine is where the apps run: each inside its project, never on the VPS itself.
type Machine interface {
	IsRunning(ctx context.Context, project string) (bool, error)
	Run(ctx context.Context, project string, in io.Reader, out, log io.Writer, command ...string) error
}

// script does the work inside a project. No text of a repository gets into it: it only gets words that are checked here,
// and everything else through its input.
//
//go:embed app.sh
var script string

// imageScript does the same in the machine of a build.
//
//go:embed image.sh
var imageScript string

const (
	quickly       = time.Minute
	installWithin = 15 * time.Minute
	buildWithin   = 30 * time.Minute
	codeWithin    = 5 * time.Minute  // for the code on its way into the project
	answerWithin  = 90 * time.Second // for a new version, until its port answers
	stopWithin    = 5 * time.Minute
	oldStaysFor   = 10 * time.Second // for what visitors are loading from the version before
	bringWithin   = 15 * time.Minute // for images on their way into the project

	maxAnswer = 4 << 20 // of a step. A project can answer anything
)

// What the exit codes of the script mean. These texts are from here, because those of a project can be anything.
var exits = map[int]string{
	80:  "The build ran out of memory",
	81:  "Railpack could not find out how to build this folder. The log says what it looked for. A Dockerfile always works",
	88:  "The image could not be brought into the instance. Perhaps its disk is full. See the log",
	90:  fmt.Sprintf("The new version did not answer on its port within %.0f seconds", answerWithin.Seconds()),
	91:  "The new version ended right after its start",
	92:  "The files of this version are not in the instance any more",
	93:  "Docker could not be installed or started in the instance",
	94:  "The repository has no such folder",
	96:  "Another program in the instance uses this port already",
	97:  "Another change of this app is still running in the instance",
	98:  "It did not start",
	124: "This took too long",
	137: "This took too long, or the instance ran out of memory",
}

// steps runs a script in one project, or in the machine of a build.
type steps struct {
	machine Machine
	project string
	log     io.Writer
	script  string // "" for the one of projects
}

// run does one step, and returns what it answers.
func (s steps) run(ctx context.Context, within time.Duration, in io.Reader, step string, args ...string) (string, error) {
	out := &answer{}
	ctx, out.stop = context.WithCancel(ctx)
	defer out.stop()
	err := s.pour(ctx, within, in, out, step, args...)
	if out.isTooLong {
		return "", errors.New("The instance answered with too much data")
	}
	if err != nil {
		return "", err
	}
	return out.text.String(), nil
}

// pour is run for an answer that is too large to keep.
func (s steps) pour(ctx context.Context, within time.Duration, in io.Reader, out io.Writer, step string, args ...string) error {
	// The limit counts inside too: a step there does not end with the program that has started it.
	seconds := strconv.Itoa(int(within.Seconds()))
	ctx, cancel := context.WithTimeoutCause(ctx, within+time.Minute, errors.New(exits[124]))
	defer cancel()
	command := append([]string{"timeout", "-k", "15", seconds, "sh", "-c", cmp.Or(s.script, script), "app.sh", step}, args...)
	if in == nil {
		in = strings.NewReader("")
	}
	err := s.machine.Run(ctx, s.project, in, out, s.log, command...)
	var exit interface{ ExitCode() int }
	switch {
	case err == nil:
		return nil
	case ctx.Err() != nil:
		return context.Cause(ctx)
	case errors.As(err, &exit):
		if text := exits[exit.ExitCode()]; text != "" {
			return errors.New(text)
		}
		return fmt.Errorf("The step %q ended with exit code %d. See the log", step, exit.ExitCode())
	}
	return err
}

type answer struct {
	text      bytes.Buffer
	stop      func()
	isTooLong bool
}

func (a *answer) Write(p []byte) (int, error) {
	if a.text.Len()+len(p) > maxAnswer {
		a.isTooLong = true
		a.stop()
		return 0, errors.New("too long")
	}
	return a.text.Write(p)
}

// setUp installs Docker the first time, and brings the script that starts the app together with the project.
func (s steps) setUp(ctx context.Context) error {
	_, err := s.run(ctx, installWithin, strings.NewReader(script), "setup")
	return err
}

// running is what the project says that visitors get, zero for nothing.
type running struct {
	kind          Kind
	version, slot int
	port          int
}

func (r running) words() []string {
	return []string{string(r.kind), strconv.Itoa(r.version), strconv.Itoa(r.slot), strconv.Itoa(r.port)}
}

func (s steps) running(ctx context.Context) (running, error) {
	text, err := s.run(ctx, quickly, nil, "state")
	if err != nil {
		return running{}, err
	}
	f := strings.Fields(text)
	if len(f) != 4 || f[0] != string(Docker) && f[0] != string(Compose) {
		return running{}, nil
	}
	version, err1 := strconv.Atoi(f[1])
	slot, err2 := strconv.Atoi(f[2])
	port, err3 := strconv.Atoi(f[3])
	if errors.Join(err1, err2, err3) != nil || version < 1 || slot < 0 || slot > 2 || port < 1 || port > 65535 || Kind(f[0]) == Docker && slot == 0 {
		return running{}, nil
	}
	return running{Kind(f[0]), version, slot, port}, nil
}

func (s steps) live(ctx context.Context, r running) error {
	_, err := s.run(ctx, quickly, nil, "live", r.words()...)
	return err
}

// stop ends what runs, a while after visitors have stopped to get there.
func (s steps) stop(ctx context.Context, r running, after time.Duration) error {
	name := "vps-app"
	if r.kind == Docker {
		name += "-" + strconv.Itoa(r.slot)
	}
	_, err := s.run(ctx, stopWithin, nil, "stop", name, strconv.Itoa(int(after.Seconds())))
	return err
}

func (s steps) send(ctx context.Context, within time.Duration, model any, step string, args ...string) (string, error) {
	raw, err := json.Marshal(model)
	if err != nil {
		return "", err
	}
	return s.run(ctx, within, bytes.NewReader(raw), step, args...)
}

var errStopped = project.ErrStopped
