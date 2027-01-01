package domains

import (
	"context"
	"errors"
	"slices"
	"testing"

	"vps-control/internal/project"
)

// withFunctions has the functions hello and nightly.
func withFunctions(t *testing.T) (*fixture, *fakeProjects) {
	f := setup(t)
	functions := &fakeProjects{open: map[string][]int{"hello": nil, "nightly": nil}}
	f.Functions = functions
	f.here = []string{"shop", "blog", "hello", "nightly"}
	return f, functions
}

func TestAFunctionGoesPublic(t *testing.T) {
	f, functions := withFunctions(t)
	hello := Domain{Function: "hello"}
	f.useBase(base)
	if name, isPublic := f.AddressOf(hello); name != "hello.example.com" || isPublic {
		t.Errorf("before: %s, %v", name, isPublic)
	}
	if len(functions.open["hello"]) != 0 {
		t.Error("it is open before anybody has published it")
	}
	f.publishes(hello, "hello")
	f.publishes(shop(80), "shop")
	if got := f.rules()[0]; got.Hostname != "hello.example.com" || got.Service != "unix:/var/lib/vps-control-web/hello.80.sock" {
		t.Errorf("%+v", got)
	}
	if !slices.Equal(functions.open["hello"], []int{project.FunctionPort}) || len(functions.open["nightly"]) != 0 {
		t.Errorf("open: %v", functions.open)
	}
	if _, ok := f.State().Progress["hello.example.com"]; !ok {
		t.Error("nobody looks whether the new name works")
	}
	// A name that was typed keeps the door open, until it goes too.
	f.setTo(Domain{Name: "own.example.net", Function: "hello"})
	if err := f.Unpublish(t.Context(), hello); err != nil || len(functions.open["hello"]) != 1 {
		t.Errorf("%v, open: %v", err, functions.open)
	}
	if err := f.Remove(t.Context(), Domain{Name: "own.example.net", Project: "hello"}); err == nil {
		t.Error("removed as the name of a project")
	}
	if err := f.Remove(t.Context(), Domain{Name: "own.example.net", Function: "hello"}); err != nil || len(functions.open["hello"]) != 0 {
		t.Errorf("the door stays open: %v, %v", err, functions.open)
	}
	if err := f.Unpublish(t.Context(), hello); !errors.Is(err, ErrNotPublished) {
		t.Errorf("twice: %v", err)
	}

	f.publishes(hello, "hello")
	if err := f.RemoveAll(t.Context(), Domain{Project: "hello"}); err != nil || len(functions.open["hello"]) != 1 {
		t.Errorf("a project of this name took the address: %v", err)
	}
	if err := f.RemoveAll(t.Context(), hello); err != nil || len(functions.open["hello"]) != 0 || !slices.Equal(f.names(), []string{"shop.example.com"}) {
		t.Errorf("%v, open %v, names %v", err, functions.open, f.names())
	}
}

func TestADoorThatCouldNotCloseIsTriedAgain(t *testing.T) {
	f, functions := withFunctions(t)
	f.publishes(Domain{Function: "hello"}, "hello")
	functions.err = errors.New("Incus does not answer")
	if err := f.Unpublish(t.Context(), Domain{Function: "hello"}); err == nil {
		t.Error("no word about the door")
	}
	functions.err = nil
	f.check(t.Context())
	if len(functions.open["hello"]) != 0 || len(f.settings.Leaving) != 0 {
		t.Errorf("open %v, leaving %v", functions.open, f.settings.Leaving)
	}
	// One that is gone altogether has nothing to close.
	f.publishes(Domain{Function: "nightly"}, "nightly")
	delete(functions.open, "nightly")
	if err := f.RemoveAll(t.Context(), Domain{Function: "nightly"}); err != nil || len(f.settings.Leaving) != 0 {
		t.Errorf("%v, %v", err, f.settings.Leaving)
	}
}

func TestAFunctionKeepsItsName(t *testing.T) {
	f, functions := withFunctions(t)
	f.useBase(base)
	for _, name := range []string{"hello", "vps"} {
		if err := f.CheckName(t.Context(), name); !errors.As(err, new(TakenError)) {
			t.Errorf("%s is free: %v", name, err)
		}
	}
	f.publishes(shop(80), "shop")
	f.publishes(shop(8080), "shop-8080")
	f.here = append(f.here, "shop-8080")
	f.isRefused(Domain{Function: "shop-8080"}, "shop-8080.example.com is already used here for something else")
	f.here = f.here[:4]
	f.publishes(Domain{Function: "hello"}, "hello")
	f.useBase("example.net")
	if err := f.MoveAutomatic(t.Context(), "example.net"); err != nil {
		t.Fatal(err)
	}
	if got := f.names(); !slices.Equal(got, []string{"hello.example.net", "shop-8080.example.net", "shop.example.net"}) {
		t.Errorf("moved to %v", got)
	}
	if len(functions.open["hello"]) != 1 {
		t.Error("moving has closed the door")
	}
}

// After a backup has come back, each function that had a name gets its door again.
func TestRepairOpensFunctions(t *testing.T) {
	f, functions := withFunctions(t)
	f.publishes(Domain{Function: "hello"}, "hello")
	f.publishes(shop(80), "shop")
	functions.open["hello"] = nil
	f.restore(f.store.raw)
	f.check(t.Context())
	if len(functions.open["hello"]) != 1 || len(functions.open["nightly"]) != 0 {
		t.Errorf("open: %v", functions.open)
	}
}

func TestVisitorsOfFunctionsAreCounted(t *testing.T) {
	f, _ := withFunctions(t)
	var asked []string
	f.counting.answers = func(socket string) bool { asked = append(asked, socket); return true }
	f.counting.exists = func(string) bool { return true }
	f.publishes(Domain{Function: "hello"}, "hello")
	f.cloud.SetTunnels("healthy")
	f.check(context.Background())
	if got := f.rules()[0].Service; got != "unix:/run/vps-control-traffic/hello.80.sock" {
		t.Errorf("they come through %s", got)
	}
	if slices.Contains(asked, "/var/lib/vps-control-web/hello.80.sock") {
		t.Error("looking after the proxy starts the function")
	}
}
