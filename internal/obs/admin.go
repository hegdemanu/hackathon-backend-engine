package obs

import (
	"net/http"
	"net/http/pprof"

	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Admin routes.
const (
	PathMetrics = "/metrics"
	pathPprof   = "/debug/pprof/"
)

// AdminHandler serves /metrics and, with withPprof, /debug/pprof/. It is
// meant for a port that is not public: pprof exposes heap contents and
// lets a caller spend CPU on profiles.
func AdminHandler(withPprof bool) http.Handler {
	mux := http.NewServeMux()
	mux.Handle(PathMetrics, promhttp.HandlerFor(Registry, promhttp.HandlerOpts{Registry: Registry}))
	if withPprof {
		mux.HandleFunc(pathPprof, pprof.Index)
		mux.HandleFunc(pathPprof+"cmdline", pprof.Cmdline)
		mux.HandleFunc(pathPprof+"profile", pprof.Profile)
		mux.HandleFunc(pathPprof+"symbol", pprof.Symbol)
		mux.HandleFunc(pathPprof+"trace", pprof.Trace)
	}
	return mux
}
