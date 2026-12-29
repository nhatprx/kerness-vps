package poolsetup

import (
	"archive/tar"
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"testing/fstest"
)

func TestParseVersion(t *testing.T) {
	for tag, want := range map[string]version{"v0.0.0": {}, "v1.2.3": {1, 2, 3}, "v10.0.999999": {10, 0, 999999}} {
		if got, ok := parseVersion(tag); !ok || got != want {
			t.Errorf("%q: %v, %v", tag, got, ok)
		}
	}
	for _, tag := range []string{"", "v", "1.2.3", "v1.2", "v1.2.3.4", "v01.2.3", "v1.2.3-rc1", "v1.2.3\n", " v1.2.3", "V1.2.3", "v-1.2.3", "v1000000.0.0"} {
		if got, ok := parseVersion(tag); ok {
			t.Errorf("accepted %q as %v", tag, got)
		}
	}
}

func TestIsAfter(t *testing.T) {
	ordered := []version{{0, 0, 0}, {0, 0, 1}, {0, 0, 10}, {0, 1, 0}, {0, 2, 0}, {1, 0, 0}, {1, 0, 1}, {2, 0, 0}, {10, 0, 0}}
	for i, a := range ordered {
		for j, b := range ordered {
			if a.isAfter(b) != (i > j) {
				t.Errorf("%v after %v = %v", a, b, a.isAfter(b))
			}
		}
	}
}

// A tag becomes part of a git command, so an accepted one has to be exactly its three numbers.
func FuzzParseVersion(f *testing.F) {
	f.Add("v1.2.3")
	f.Add("v1.2.3;id")
	f.Fuzz(func(t *testing.T, tag string) {
		if v, ok := parseVersion(tag); ok && tag != fmt.Sprintf("v%d.%d.%d", v[0], v[1], v[2]) {
			t.Errorf("%q read as %v", tag, v)
		}
	})
}

func TestExpected(t *testing.T) {
	for name, want := range map[string]bool{
		"package.json": true, "src/a.mjs": true, "engine/b/c": true, "assets/logo.svg": true, "src": true,
		"": false, ".": false, "README.md": false, "srcx/a": false, "assets/other.svg": false, "assets": false,
		"src/../run.mjs": false, "src/..": false, "../src/a": false, "/src/a": false, "src//a": false, "src/a/": false, "./src/a": false,
		"package.json.bak": false, "node_modules/x": false, "run.mjs": false, ".trial": false,
	} {
		if got := expected(name); got != want {
			t.Errorf("expected(%q) = %v, want %v", name, got, want)
		}
	}
}

func FuzzUnpack(f *testing.F) {
	archive := func(entries ...tar.Header) []byte {
		var b bytes.Buffer
		w := tar.NewWriter(&b)
		for _, h := range entries {
			h.Mode = 0o777
			if err := w.WriteHeader(&h); err != nil {
				f.Fatal(err)
			}
		}
		if err := w.Close(); err != nil {
			f.Fatal(err)
		}
		return b.Bytes()
	}
	good := []tar.Header{{Name: "package.json", Typeflag: tar.TypeReg}, {Name: "src/server/server.mjs", Typeflag: tar.TypeReg}}
	f.Add(archive(good...))
	f.Add(archive(tar.Header{Name: "src/link", Typeflag: tar.TypeSymlink, Linkname: "/etc"}, tar.Header{Name: "src/link/x", Typeflag: tar.TypeReg}))
	f.Add(archive(tar.Header{Name: "src/../../out", Typeflag: tar.TypeReg}))
	f.Add(archive(tar.Header{Name: "src/a", Typeflag: tar.TypeReg}, tar.Header{Name: "src/a/b", Typeflag: tar.TypeReg}))
	f.Add([]byte("not a tar"))
	f.Fuzz(func(t *testing.T, code []byte) {
		root := t.TempDir()
		i := Installer{program: filepath.Join(root, "program"), fonts: fstest.MapFS{}}
		err := i.unpack(bytes.NewReader(code))
		if around, _ := os.ReadDir(root); len(around) != 1 || around[0].Name() != "program.new" {
			t.Fatalf("wrote outside: %v", around)
		}
		walk := filepath.WalkDir(i.next(), func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil || d.IsDir() {
				return walkErr
			}
			name, _ := filepath.Rel(i.next(), path)
			info, infoErr := d.Info()
			if infoErr != nil {
				return infoErr
			}
			ours := name == "run.mjs" || name == trial
			// Windows has no permission bits and reports every file as -rw-rw-rw-.
			open := runtime.GOOS != "windows" && info.Mode().Perm()&0o133 != 0
			if !info.Mode().IsRegular() || open || !ours && !expected(filepath.ToSlash(name)) {
				t.Errorf("%s with mode %v", name, info.Mode())
			}
			return nil
		})
		if walk != nil {
			t.Fatal(walk)
		}
		if _, missing := os.Lstat(filepath.Join(i.next(), "package.json")); err == nil && missing != nil {
			t.Error("accepted without package.json")
		}
	})
}
