package server

import "net/http"

// healthPath is the health check every program answers.
const healthPath = "/healthz"

// serveHealth answers GET and HEAD /healthz with 200 and "ok", the status every load balancer
// passes: the program listens only once OnStart is done and the VMs are loaded, so any answer says
// it serves. It runs before OnRequest, so a guard of the app does not turn the check away, and once
// the shutdown began the gate answers 503 before it. A route of the app at /healthz answers
// instead, through OnRequest.
func (s *server) serveHealth(w http.ResponseWriter, r *http.Request) bool {
	if r.URL.Path != healthPath || r.Method != "GET" && r.Method != "HEAD" {
		return false
	}
	if _, own := s.routes[healthPath]; own {
		return false
	}
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Type", "text/plain; charset=utf-8")
	h.Set("Content-Length", "2")
	w.WriteHeader(http.StatusOK)
	if r.Method == "GET" {
		_, _ = w.Write([]byte("ok"))
	}
	return true
}
