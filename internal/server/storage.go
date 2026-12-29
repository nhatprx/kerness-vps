package server

import (
	"context"
	"net/http"

	"vps-control/internal/domains"
	"vps-control/internal/storage"
)

// Storage keeps files for apps.
type Storage interface {
	State(ctx context.Context) (storage.State, error)
	CreateBucket(ctx context.Context, name string, limitGB int, origins []string) error
	ConfigureBucket(ctx context.Context, name string, limitGB int, origins []string) error
	DeleteBucket(ctx context.Context, name string, withFiles bool) error
	CreateKey(ctx context.Context, name string, rights map[string]storage.Right) (id, secret string, err error)
	SetRights(ctx context.Context, id string, rights map[string]storage.Right) error
	DeleteKey(ctx context.Context, id string) error
}

func (s *server) storage(_ http.ResponseWriter, r *http.Request) (any, error) {
	return s.Storage.State(r.Context())
}

func (s *server) createBucket(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Name    string   `json:"name"`
		LimitGB int      `json:"limitGB"`
		Origins []string `json:"origins"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	return nil, s.logged(r, "Create bucket "+in.Name, func(ctx context.Context) error {
		return s.Storage.CreateBucket(ctx, in.Name, in.LimitGB, in.Origins)
	})
}

func (s *server) configureBucket(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		LimitGB int      `json:"limitGB"`
		Origins []string `json:"origins"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	name := r.PathValue("name")
	return nil, s.logged(r, "Change bucket "+name, func(ctx context.Context) error {
		return s.Storage.ConfigureBucket(ctx, name, in.LimitGB, in.Origins)
	})
}

func (s *server) deleteBucket(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Confirm   string `json:"confirm"`
		WithFiles bool   `json:"withFiles"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	name := r.PathValue("name")
	if in.Confirm != name {
		return nil, badRequest("The bucket name you typed does not match")
	}
	return nil, s.logged(r, "Delete bucket "+name, func(ctx context.Context) error {
		return s.Storage.DeleteBucket(ctx, name, in.WithFiles)
	})
}

func (s *server) createStorageKey(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Name   string                   `json:"name"`
		Rights map[string]storage.Right `json:"rights"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	var id, secret string
	err := s.logged(r, "Create storage key "+in.Name, func(ctx context.Context) (err error) {
		id, secret, err = s.Storage.CreateKey(ctx, in.Name, in.Rights)
		return err
	})
	return map[string]string{"id": id, "secret": secret}, err
}

func (s *server) setStorageRights(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Rights map[string]storage.Right `json:"rights"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	id := r.PathValue("id")
	return nil, s.logged(r, "Change rights of storage key "+id, func(ctx context.Context) error {
		return s.Storage.SetRights(ctx, id, in.Rights)
	})
}

func (s *server) deleteStorageKey(_ http.ResponseWriter, r *http.Request) (any, error) {
	id := r.PathValue("id")
	return nil, s.logged(r, "Delete storage key "+id, func(ctx context.Context) error { return s.Storage.DeleteKey(ctx, id) })
}

func (s *server) setProjectStorage(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		On bool `json:"on"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	name := r.PathValue("project")
	label := "Disconnect project " + name + " from Storage"
	if in.On {
		label = "Connect project " + name + " to Storage"
	}
	return nil, s.logged(r, label, func(ctx context.Context) error { return s.Projects.SetStorage(ctx, name, in.On) })
}

func (s *server) setStorageDomain(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Token string `json:"token"` // empty keeps the stored one
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	d := domains.Domain{Name: r.PathValue("domain"), Storage: true}
	return nil, s.logged(r, "Connect "+d.Name+" to Storage", func(ctx context.Context) error {
		return s.Domains.Set(ctx, d, in.Token)
	})
}

func (s *server) removeStorageDomain(_ http.ResponseWriter, r *http.Request) (any, error) {
	name := r.PathValue("domain")
	return nil, s.logged(r, "Remove domain "+name+" of Storage", func(ctx context.Context) error { return s.Domains.Remove(ctx, "", name) })
}
