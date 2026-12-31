package server

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"sync/atomic"

	"vps-control/internal/project"
	"vps-control/internal/store"
)

const maxBody = 64 << 10 // of an ordinary request

type wholeBodyKey struct{}

// limitBody is for every request, before anybody knows who sends it. What may be longer asks for wholeBody.
func limitBody(w http.ResponseWriter, r *http.Request) *http.Request {
	whole := r.Body
	r = r.WithContext(context.WithValue(r.Context(), wholeBodyKey{}, whole))
	r.Body = http.MaxBytesReader(w, whole, maxBody)
	return r
}

func wholeBody(w http.ResponseWriter, r *http.Request, most int64) io.ReadCloser {
	if whole, ok := r.Context().Value(wholeBodyKey{}).(io.ReadCloser); ok {
		return http.MaxBytesReader(w, whole, most)
	}
	return r.Body
}

// arriving notices when the connection is lost. The program that reads it goes on for a moment after that.
type arriving struct {
	io.Reader
	isLost atomic.Bool
}

func (a *arriving) Read(p []byte) (int, error) {
	n, err := a.Reader.Read(p)
	if err != nil && err != io.EOF {
		a.isLost.Store(true)
	}
	return n, err
}

var (
	errTooManyUploads = failure{http.StatusTooManyRequests, "Too many files are being uploaded. Wait until some of them are done"}
	errFileThere      = failure{http.StatusConflict, project.ErrFileThere.Error()}
)

// uploadFile puts a part of a file into a project, whose bytes are the body. The page sends one part after the other, so
// the first request can also be one without any, which only asks whether the file can go there.
func (s *server) uploadFile(w http.ResponseWriter, r *http.Request) (any, error) {
	name, query := r.PathValue("project"), r.URL.Query()
	offset, err := strconv.ParseInt(query.Get("offset"), 10, 64)
	if err != nil || r.ContentLength < 0 {
		return nil, badRequest("The data sent is not valid")
	}
	if r.ContentLength > project.MaxPart {
		return nil, failure{http.StatusRequestEntityTooLarge, "This part of the file is too large"}
	}
	person := visitor(r).ID
	body := &arriving{Reader: wholeBody(w, r, project.MaxPart)}
	// Otherwise the browser can see a lost connection, and not the answer.
	defer func() {
		if r.Context().Err() == nil {
			_, _ = io.Copy(io.Discard, body)
		}
	}()
	if !s.uploads.add(person) {
		return nil, errTooManyUploads
	}
	defer s.uploads.done(person)
	part := project.Part{
		Path: query.Get("path"), ID: query.Get("id"), Offset: offset, Size: r.ContentLength,
		IsLast: query.Get("last") == "true", IsReplace: query.Get("replace") == "true", Content: body,
	}
	// It ends when the person loses the right, or leaves.
	err = s.Projects.Put(r.Context(), name, part)
	if errors.Is(err, project.ErrFileThere) {
		return nil, errFileThere
	}
	switch label := "Upload " + part.Path + " to instance " + name; {
	case r.Context().Err() != nil || body.isLost.Load(): // the page sends it again
	case err != nil:
		s.event(r, store.Action, label+": "+err.Error(), false)
	case part.IsLast:
		s.event(r, store.Action, label, true)
	}
	return nil, appError(r, err)
}
