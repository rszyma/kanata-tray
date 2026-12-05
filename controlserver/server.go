package controlserver

import (
	"fmt"
	"net"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/labstack/gommon/log"

	"github.com/rszyma/kanata-tray/supervisor"
)

// All possible status codes: 200, 400, 500

type Opts struct {
	ServeKanataLogs bool
}

type handlers struct {
	sup *supervisor.Supervisor
}

func ListenTCP(port int) (net.Listener, error) {
	return net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
}

// Serves the control API on ln until it fails.
func Serve(s *supervisor.Supervisor, ln net.Listener, opts Opts) error {
	h := handlers{sup: s}

	mux := chi.NewRouter()

	srv := &http.Server{
		Handler:      mux,
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 10 * time.Second,
		IdleTimeout:  60 * time.Second,
	}

	mux.NotFound(WrapGenericResp(h.notFound))

	mux.HandleFunc("/stop/{preset_name}", WrapGenericResp(h.stopSpecific))
	mux.HandleFunc("/stop_all", WrapGenericResp(h.stopAll))
	mux.HandleFunc("/start/{preset_name}", WrapGenericResp(h.startSpecific))
	mux.HandleFunc("/start_all_default", WrapGenericResp(h.startAllDefault))
	mux.HandleFunc("/toggle/{preset_name}", WrapGenericResp(h.toggleSpecific))
	mux.HandleFunc("/toggle_all_default", WrapGenericResp(h.toggleAllDefault))

	mux.Get("/events", h.events)
	if opts.ServeKanataLogs {
		mux.Get("/kanata_log/{preset_name}", h.kanataLog)
	} else {
		mux.Get("/kanata_log/{preset_name}", WrapGenericResp(h.kanataLogDisabled))
	}

	log.Infof("Control server running at %s", ln.Addr())

	return srv.Serve(ln)
}
