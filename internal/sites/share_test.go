package sites

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func unpackAll(r io.Reader, target string) error {
	_, err := unpack(r, target, noLimit, io.Discard)
	return err
}

func TestSizeOfASite(t *testing.T) {
	f := setup(t)
	if err := f.Create(t.Context(), blog, nil); err != nil {
		t.Fatal(err)
	}
	if s := f.List()[0]; s.DiskGB != 1 {
		t.Errorf("an empty site counts for %d GB", s.DiskGB)
	}
	f.push(map[string]string{"large.txt": strings.Repeat("the same again and again\n", 1000)})
	f.step("blog")
	// Two small pages, 25,000 bytes in seven blocks, and one block with the smaller version of that.
	const want = (2 + 7 + 1) * block
	if got := f.List()[0].Deployments[0].Size; got != want {
		t.Errorf("size %d, want %d", got, want)
	}
	// One from before sizes were kept is measured at the start.
	if err := f.change("blog", func(s *site) error { s.Deployments[0].Size = 0; return nil }); err != nil {
		t.Fatal(err)
	}
	f.restart()
	if got := f.List()[0].Deployments[0].Size; got != want {
		t.Errorf("measured %d, want %d", got, want)
	}
}

func TestASiteStaysWithinItsRoom(t *testing.T) {
	f := setup(t)
	if err := f.Create(t.Context(), blog, nil); err != nil {
		t.Fatal(err)
	}
	room := int64(5 * block) // two deployments of two pages, and not a third one
	f.Share(func(string) string { return "" }, func(context.Context, string) (int64, error) { return room, nil })
	f.step("blog")
	for range 2 {
		_ = f.Deploy(t.Context(), "blog")
		f.step("blog")
	}
	s := f.List()[0]
	if s.Live != 3 || !s.Deployments[1].Kept || s.Deployments[2].Kept {
		t.Errorf("the oldest did not make room: %+v", s)
	}
	if _, err := os.Stat(f.files("blog", 1)); !os.IsNotExist(err) {
		t.Errorf("its files are still there: %v", err)
	}
	// Too large alone: visitors keep what they have, and nothing of it stays.
	f.push(map[string]string{"index.html": strings.Repeat("x", 6*block)})
	f.step("blog")
	if s = f.List()[0]; s.Live != 3 || s.Deployments[0].State != Failed || !strings.Contains(s.Deployments[0].Error, "disk that are left") {
		t.Errorf("%+v", s)
	}
	if left, _ := filepath.Glob(f.files("blog", 4) + "*"); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
	f.expect("/", "one")
}

func TestNobodyKeepsTheOthersWaiting(t *testing.T) {
	f := setup(t)
	f.Share(func(site string) string { return site[:1] }, func(context.Context, string) (int64, error) { return noLimit, nil })
	for _, name := range []string{"a1", "a2", "a3", "b1"} {
		c := blog
		c.Name = name
		if err := f.Create(t.Context(), c, nil); err != nil {
			t.Fatal(err)
		}
		f.look(t.Context(), name)
	}
	var order []string
	for {
		before := len(f.notices)
		if !f.buildNext(t.Context()) {
			break
		}
		order = append(order, strings.Fields(f.notices[before])[2])
	}
	if got := strings.Join(order, " "); got != "a1: b1: a2: a3:" {
		t.Errorf("built %s", got)
	}
}
