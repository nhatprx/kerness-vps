package storage

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// info builds what Garage says, in its own words.
func info[T any](t *testing.T, raw string) (v T) {
	t.Helper()
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestRoom(t *testing.T) {
	limit := func(limit, stored, unfinished int64) bucketInfo {
		size := limit * gib
		return bucketInfo{Quotas: quotas{MaxSize: &size}, Bytes: stored * gib, UnfinishedBytes: unfinished * gib}
	}
	for _, tc := range []struct {
		name    string
		free    int64
		buckets []bucketInfo
		want    int64
	}{
		{"empty", 20, nil, 15},
		{"the reserve alone", 5, nil, 0},
		{"a full disk", -3, nil, 0},
		{"a promise", 20, []bucketInfo{limit(10, 0, 0)}, 5},
		{"a promise partly used", 20, []bucketInfo{limit(10, 3, 1)}, 9},
		{"two promises", 40, []bucketInfo{limit(10, 0, 0), limit(20, 5, 0)}, 10},
		{"over its limit gives nothing back", 20, []bucketInfo{limit(2, 9, 0)}, 15},
		{"without a limit", 20, []bucketInfo{{Bytes: 3 * gib}}, 15},
		{"promised too much", 10, []bucketInfo{limit(30, 0, 0)}, 0},
	} {
		if got := room(tc.free*gib, tc.buckets); got != tc.want*gib {
			t.Errorf("%s: %.2f GB, want %d", tc.name, float64(got)/gib, tc.want)
		}
	}
}

type brokenProjects struct{}

func (brokenProjects) DiskFree(context.Context) (uint64, error) { return 0, errors.New("unknown") }

func TestCheckLimit(t *testing.T) {
	// 20 GB are left, the projects may write 5 of them, and 5 are kept: room for 10.
	m := &Manager{projects: fakeProjects(5 * gib), diskFree: func() (int64, error) { return 20 * gib, nil }}
	full := &Manager{projects: fakeProjects(0), diskFree: func() (int64, error) { return 0, nil }}
	unknown := &Manager{projects: brokenProjects{}, diskFree: func() (int64, error) { return 100 * gib, nil }}
	for _, tc := range []struct {
		name          string
		m             *Manager
		limit, before int
		stored        int64
		refused       string // part of the reason
	}{
		{"zero", m, 0, 0, 0, "at least 1 GB"},
		{"all the room", m, 10, 0, 0, ""},
		{"one too many", m, 11, 0, 0, "a limit of 10 GB"},
		{"what it holds needs no room again", m, 14, 4, 4 * gib, ""},
		{"beyond that", m, 15, 4, 4 * gib, "a limit of 14 GB"},
		{"below what it holds", m, 2, 5, 2*gib + 1, "already holds 2.0 GB"},
		{"just what it holds", m, 2, 5, 2 * gib, ""},
		{"smaller on a full disk", full, 3, 8, 0, ""},
		{"the same on a full disk", full, 8, 8, 0, ""},
		{"bigger on a full disk", full, 9, 8, 0, "a limit of 8 GB"},
		{"new on a full disk", full, 1, 0, 0, "no room for another bucket"},
		{"the projects do not say", unknown, 1, 0, 0, "unknown"},
		{"no question for a limit that does not grow", unknown, 3, 3, 0, ""},
	} {
		err := tc.m.checkLimit(t.Context(), tc.limit, tc.before, tc.stored, nil)
		if tc.refused == "" && err != nil || tc.refused != "" && (err == nil || !strings.Contains(err.Error(), tc.refused)) {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
}

func TestDescribe(t *testing.T) {
	got := describe(info[bucketInfo](t, `{"globalAliases":["photos","old"],"objects":3,"bytes":10,"unfinishedMultipartUploadBytes":5,
		"quotas":{"maxSize":2147483648},"corsRules":[{"AllowedOrigin":["https://a"]},{"AllowedOrigin":["https://b"]}],"created":"2026-01-01T00:00:00Z"}`))
	want := Bucket{Name: "photos", CreatedAt: 1767225600000, Bytes: 15, Objects: 3, LimitGB: 2, Origins: []string{"https://a", "https://b"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%+v, want %+v", got, want)
	}
}

func TestDescribeKey(t *testing.T) {
	k := info[keyInfo](t, `{"accessKeyId":"GK1","name":"app","buckets":[
		{"id":"1","globalAliases":["reads"],"permissions":{"read":true}},
		{"id":"2","globalAliases":["writes"],"permissions":{"read":true,"write":true}},
		{"id":"3","globalAliases":["paused"],"permissions":{"read":true}},
		{"id":"4","globalAliases":["owner-only"],"permissions":{"owner":true}},
		{"id":"5","globalAliases":["denied"],"permissions":{}},
		{"id":"6","globalAliases":[],"permissions":{"write":true}}]}`)
	// The right to write that a pause took is still shown, but only for this key.
	got := describeKey(k, []grant{{"GK1", "3"}, {"GK2", "1"}})
	want := map[string]Right{"reads": Read, "writes": Write, "paused": Write}
	if !reflect.DeepEqual(got.Rights, want) || got.ID != "GK1" || got.Name != "app" || got.CreatedAt != 0 {
		t.Errorf("%+v", got)
	}
}

func TestBucketNames(t *testing.T) {
	for name, ok := range map[string]bool{
		"abc": true, "a-b": true, "123": true, strings.Repeat("a", 63): true,
		"ab": false, strings.Repeat("a", 64): false, "-ab": false, "ab-": false, "Abc": false, "a.b": false,
		"a_b": false, "a/b": false, "a b": false, "abc\n": false, "": false,
	} {
		if bucketName.MatchString(name) != ok {
			t.Errorf("%q: want %v", name, ok)
		}
	}
}

func TestOrigins(t *testing.T) {
	for origin, ok := range map[string]bool{
		"https://shop.example.com": true, "http://localhost:3000": true, "http://10.0.0.2": true,
		"": false, "*": false, "https://*.example.com": false, "shop.example.com": false, "ftp://a": false,
		"https://a/": false, "https://a/path": false, "https://a?x": false, "https://user@a": false,
		"https://a:123456": false, "https://-a": false, "https://a-": false, "https://a\n": false,
	} {
		if err := checkOrigins([]string{"https://fine.example", origin}); (err == nil) != ok {
			t.Errorf("%q: %v, want ok = %v", origin, err, ok)
		}
	}
	many := slices.Repeat([]string{"https://a"}, maxOrigins+1)
	if checkOrigins(many) == nil || checkOrigins(many[:maxOrigins]) != nil {
		t.Errorf("the limit of %d websites", maxOrigins)
	}
}

// Whatever passes is put into the CORS rules, so it has to be an origin and nothing else.
func FuzzOrigins(f *testing.F) {
	for _, seed := range []string{"https://shop.example.com", "http://a:80", "https://a/b", "https://a@b", "http://a.b:1#c", "*"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, origin string) {
		if checkOrigins([]string{origin}) != nil {
			return
		}
		u, err := url.Parse(origin)
		if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
			u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.ContainsAny(origin, "* \r\n") {
			t.Errorf("accepted %q", origin)
		}
	})
}

var escaped = regexp.MustCompile(`^([A-Za-z0-9._~/-]|%[0-9A-F]{2})*$`)

func FuzzEscape(f *testing.F) {
	for _, seed := range []string{"/b/a b+%é~_.-/x", "/b/?#&=", "/b/\x00\xff", "%2F"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, path string) {
		got := escape(path)
		if back, err := url.PathUnescape(got); err != nil || back != path || !escaped.MatchString(got) {
			t.Errorf("escape(%q) = %q", path, got)
		}
	})
}

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func answer(status int, body string) (*http.Response, error) {
	return &http.Response{StatusCode: status, Status: http.StatusText(status), Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
}

// emptying runs empty against a server that lists first, then nothing, and returns the paths that were deleted.
func emptying(first string, listStatus, deleteStatus int) (deleted []string, err error) {
	lists := 0
	client := &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodDelete {
			deleted = append(deleted, r.URL.Path)
			return answer(deleteStatus, "")
		}
		if lists++; lists > 1 {
			return answer(listStatus, "<ListBucketResult></ListBucketResult>")
		}
		return answer(listStatus, first)
	})}
	return deleted, s3{client, "id", "secret"}.empty(context.Background(), "photos")
}

func TestEmptyReadsEncodedNames(t *testing.T) {
	list := "<ListBucketResult><Contents><Key>a+b%2Bc</Key></Contents><Contents><Key>d%2F%C3%A9%26</Key></Contents></ListBucketResult>"
	deleted, err := emptying(list, 200, 204)
	if want := []string{"/photos/a b+c", "/photos/d/é&"}; err != nil || !slices.Equal(deleted, want) {
		t.Errorf("deleted %q, %v; want %q", deleted, err, want)
	}
	for name, tc := range map[string]struct {
		list                 string
		listStatus, deletion int
	}{
		"the list is refused":   {list, 403, 204},
		"a delete is refused":   {list, 200, 403},
		"not XML":               {"<ListBucketResult><Contents>", 200, 204},
		"a name that is broken": {"<r><Contents><Key>%zz</Key></Contents></r>", 200, 204},
	} {
		if _, err := emptying(tc.list, tc.listStatus, tc.deletion); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

// Names of files come from whoever uploads, so no list may lead a delete out of the bucket.
func FuzzEmptyList(f *testing.F) {
	for _, seed := range []string{
		"<r><Contents><Key>a</Key></Contents></r>", "<r><Contents><Key>%2F..%2Fother</Key></Contents></r>",
		"<r><Contents/></r>", "<r><Contents><Key>%</Key></Contents></r>", "", "<",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, list string) {
		deleted, _ := emptying(list, 200, 204)
		for _, path := range deleted {
			if !strings.HasPrefix(path, "/photos/") {
				t.Errorf("deleted %q", path)
			}
		}
	})
}

func TestProblemsAreSaidOnce(t *testing.T) {
	var said []bool
	m := &Manager{notice: func(_ string, ok bool) { said = append(said, ok) }}
	broken := errors.New("broken")
	report := func(times int, err error) {
		for range times {
			m.report(t.Context(), err)
		}
	}
	report(toleratedFailures-1, broken)
	report(1, nil) // a short problem is not worth a word
	report(toleratedFailures-1, broken)
	if len(said) != 0 {
		t.Fatalf("said %v too early", said)
	}
	report(10, broken)
	report(3, nil)
	if !slices.Equal(said, []bool{false, true}) {
		t.Errorf("said %v, want one problem and one recovery", said)
	}
}
