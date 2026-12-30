package domains

import (
	"context"
	"testing"

	"vps-control/internal/system"
)

func TestHasGroup(t *testing.T) {
	status := "Name:\tcloudflared\nGid:\t990\t990\t990\t990\nGroups:\t985 990 \n"
	if !hasGroup(status, "985") || hasGroup(status, "98") || hasGroup("Groups:\t\n", "985") || hasGroup("Gid:\t985\n", "985") {
		t.Error("the wrong groups")
	}
}

// Visitors of websites feel a restart, so there is one only when it is needed.
func TestOpenDoors(t *testing.T) {
	for name, has := range map[string][]bool{"already": {true}, "just started": {false, true}, "from an older version": nil} {
		restarts, asked := 0, 0
		c := Cloudflared{
			Act: func(_ context.Context, service string, verb system.Verb) error {
				if service != unit || verb != "restart" {
					t.Error(service, verb)
				}
				restarts++
				return nil
			},
			HasDoors: func(context.Context) (bool, error) {
				asked++
				return asked <= len(has) && has[asked-1], nil
			},
		}
		if err := c.OpenDoors(t.Context()); err != nil || (restarts == 1) != (has == nil) {
			t.Errorf("%s: %d restarts, %v", name, restarts, err)
		}
	}
}

func TestOnlyDoorsNeedTheGroup(t *testing.T) {
	f := setup(t)
	if err := f.Set(t.Context(), Domain{Name: "shop.example.com", Project: "shop", Port: 80}, false); err != nil || f.connector.doors != 0 {
		t.Error(f.connector.doors, err)
	}
	if err := f.SetBase(t.Context(), "example.com", map[string]string{OwnerDoor: "home", DevDoor: "team"}, false); err != nil || f.connector.doors == 0 {
		t.Error(f.connector.doors, err)
	}
}
