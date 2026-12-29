package agent

import (
	"net/http"
	"net/http/httptest"
)

// newChatServer is httptest.NewServer for a double of a model server that does
// not say its context: a run's questions about it get the 404 such a server
// gives, and h sees only the rest.
func newChatServer(h http.Handler) *httptest.Server {
	mux := http.NewServeMux()
	mux.Handle("/", h)
	for _, path := range []string{"/props", "/api/v1/models", "/api/v0/models", "/api/show"} {
		mux.Handle(path, http.NotFoundHandler())
	}
	return httptest.NewServer(mux)
}
