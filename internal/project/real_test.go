package project

import (
	"io"
	"os"
	"strings"
	"testing"
)

// TestRealBuild makes the machine for builds and builds with it. It needs Incus as install.sh sets it up.
func TestRealBuild(t *testing.T) {
	if os.Getenv("BUILD_FOR_REAL") == "" {
		t.Skip("needs BUILD_FOR_REAL and Incus, on a computer that is thrown away")
	}
	m := New(Socket, func() uint64 { return 8 << 30 })
	build := func(script string) (result, log string, err error) {
		var said strings.Builder
		err = m.Build(t.Context(), Build{Source: strings.NewReader(strings.Repeat("\x00", 1024)), Script: script, Output: "dist", Log: &said, Receive: func(tar io.Reader) error {
			raw, err := io.ReadAll(tar)
			result = string(raw)
			return err
		}})
		return result, said.String(), err
	}
	// The second one starts from the machine that the first one made.
	for range 2 {
		result, log, err := build(`set -e; node --version; npm view is-odd version; mkdir dist; echo "it works" >dist/index.html`)
		if err != nil || !strings.Contains(result, "it works") || strings.Contains(log, "without") {
			t.Fatalf("%v\n%s", err, log)
		}
	}
	if _, log, err := build("exit 3"); err == nil || !strings.Contains(err.Error(), "exit code 3") {
		t.Errorf("%v\n%s", err, log)
	}
	if err := m.CleanBuilds(t.Context()); err != nil {
		t.Error(err)
	}
}
