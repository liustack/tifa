package server

import "net/http"

// healthPath is the health check every program answers.
const healthPath = "/healthz"

// serveHealth answers GET and HEAD /healthz with 204 and no body: the program listens only once
// OnStart is done and the VMs are loaded, so any answer says it serves. It runs before OnRequest,
// so a guard of the app does not turn the check away, and once the shutdown began the gate
// answers 503 before it. A route of the app at /healthz answers instead, through OnRequest.
func (s *server) serveHealth(w http.ResponseWriter, r *http.Request) bool {
	if r.URL.Path != healthPath || r.Method != "GET" && r.Method != "HEAD" {
		return false
	}
	if _, own := s.routes[healthPath]; own {
		return false
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
	return true
}
