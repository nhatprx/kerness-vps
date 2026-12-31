package apps

import (
	"os"
	"strings"
	"testing"
)

// A project has the same settings for Docker, whether it was made with it or got it later.
func TestSettingsOfDocker(t *testing.T) {
	const end = "END\n"
	read := func(path string) string {
		t.Helper()
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		_, rest, ok1 := strings.Cut(string(raw), "daemon.json")
		_, rest, ok2 := strings.Cut(rest, "<<'"+strings.TrimSpace(end)+"'\n")
		text, _, ok3 := strings.Cut(rest, end)
		if !ok1 || !ok2 || !ok3 {
			t.Fatalf("%s has no settings", path)
		}
		return text
	}
	if here, there := read("app.sh"), read("../project/ready.sh"); here != there || !strings.Contains(here, "max-size") {
		t.Errorf("%s\n%s", here, there)
	}
}
