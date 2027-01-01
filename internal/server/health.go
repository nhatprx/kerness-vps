package server

import (
	"net/http"

	"vps-control/internal/accounts"
	"vps-control/internal/stats"
	"vps-control/internal/traffic"
)

// instanceHealth is what the list of instances says about one, next to what the lists of projects, sites and functions say.
type instanceHealth struct {
	stats.Key
	Health   stats.Health     `json:"health"`
	Forecast []stats.Forecast `json:"forecast"`
	Requests int64            `json:"requests"` // of the last 24 hours, as Errors and Visitors
	Errors   int64            `json:"errors"`
	Visitors int64            `json:"visitors"`
}

// health leaves out what the visitor may not see.
func (s *server) health(_ http.ResponseWriter, r *http.Request) (any, error) {
	p := visitor(r)
	list := []instanceHealth{}
	for _, i := range s.Stats.Instances() {
		if i.Kind == traffic.OfProject && p.May(accounts.View, i.Name) || i.Kind == traffic.OfSite && p.MaySite(accounts.View, i.Name) ||
			i.Kind == stats.OfFunction && p.OwnsFunction(s.Functions.PersonOf(i.Name)) {
			list = append(list, instanceHealth{i.Key, i.Health, i.Forecast, i.Requests, i.Errors, i.Visitors})
		}
	}
	return list, nil
}
