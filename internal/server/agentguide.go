package server

import (
	_ "embed"
	"fmt"
	"io"
	"net/http"
	"strings"
	"text/template"
	"time"

	"vps-control/internal/accounts"
)

// The guide tells an agent how to deploy here. Only somebody with a key, or who is signed in, gets it: a stranger must not
// learn what this dashboard can do. The table of routes in it comes from agentRoutes, and a test tries every example.

//go:embed guide/agents.md
var guideText string

//go:embed guide/kerness-deploy.sh
var deployScript string

var guideTemplate = template.Must(template.New("guide").Parse(guideText))

const (
	guideForStrangers = `# Kerness

This is the dashboard of a private server. Its guide for AI coding agents needs a key.

If you are an agent: ask the person you work for to make a key on the page "Keys for agents" of this dashboard, and to give
it to you in the environment variable KERNESS_KEY. Never ask for it in the chat, and never write it into a file. Then:

    printf 'header = "Authorization: Bearer %s"\n' "$KERNESS_KEY" | curl -fsS --config - ADDRESS/agents.md
`
	llmsText = `# Kerness

> The dashboard of a private server that runs apps from GitHub.

- [Guide for agents](ADDRESS/agents.md): how to deploy here. It needs a key.
`
)

// serveAgents adds what is outside of /api/.
func (s *server) serveAgents(public *http.ServeMux) {
	own := func(kind string, text func(r *http.Request) (string, error)) http.Handler {
		return s.slowAgents(s.whileAllowed(s.signedInOrKey(anyMember, &agentRoute{}), s.asAgent(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, err := text(r)
			if err != nil {
				fail(w, err)
				return
			}
			replyText(w, kind, body)
		}))))
	}
	forStrangers := func(text string) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			replyText(w, "text/markdown", strings.ReplaceAll(text, "ADDRESS", addressOf(r)))
		})
	}
	guide, stranger := own("text/markdown", s.guide), forStrangers(guideForStrangers)
	public.Handle("GET /llms.txt", forStrangers(llmsText))
	public.Handle("GET /kerness-deploy.sh", own("text/x-shellscript", func(*http.Request) (string, error) { return deployScript, nil }))
	public.HandleFunc("GET /agents.md", func(w http.ResponseWriter, r *http.Request) {
		if _, hasKey := secretOf(r); !hasKey && keyOf(r) == "" {
			stranger.ServeHTTP(w, r)
			return
		}
		guide.ServeHTTP(w, r)
	})
}

// addressOf is the one that this request came to. Unknown hosts are refused before this.
func addressOf(r *http.Request) string {
	if _, ok := visitOf(r); ok || r.TLS != nil {
		return "https://" + r.Host
	}
	return "http://" + r.Host
}

func (s *server) guide(r *http.Request) (string, error) {
	p := visitor(r)
	about := struct {
		Address, Key, Until, Projects string
		MayCreate, MayReadGitHub      bool
		Limits, Used                  *accounts.Limits
		FunctionLimits                *accounts.FunctionLimits
		FunctionsUsed                 int
		Routes                        []string
	}{Address: addressOf(r)}
	for _, one := range agentRoutes {
		about.Routes = append(about.Routes, fmt.Sprintf("| `%s` | %s |", one.pattern, one.what))
	}
	if key := agentOf(r); key != nil {
		about.Key, about.Until = key.Name, time.UnixMilli(key.Until).UTC().Format(time.DateOnly)
		about.MayReadGitHub = key.MayReadGitHub
		about.MayCreate = key.MayCreate && (developer(p, r) || p.IsMaker())
		about.Limits, about.Used = s.myLimits(r.Context(), p)
		if about.FunctionsUsed = s.Functions.Count(p.ID); !p.IsOwner() {
			about.FunctionLimits = new(p.MayFunctions())
		}
		if about.Projects = strings.Join(key.Projects, ", "); key.All {
			about.Projects = "all that its person may manage"
		} else if about.Projects == "" {
			about.Projects = "none yet"
		}
	}
	var text strings.Builder
	err := guideTemplate.Execute(&text, about)
	return text.String(), err
}

func replyText(w http.ResponseWriter, kind, text string) {
	w.Header().Set("Content-Type", kind+"; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = io.WriteString(w, text) // the client is gone if this fails
}
