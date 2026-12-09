package controlserver

import (
	"fmt"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/labstack/gommon/log"

	"github.com/rszyma/kanata-tray/supervisor"
)

// All possible status codes: 200, 400, 500

type handlers struct {
	sup *supervisor.Supervisor
}

func RunControlServer(s *supervisor.Supervisor, port int) error {
	h := handlers{sup: s}

	mux := chi.NewRouter()

	srv := &http.Server{
		Addr:         fmt.Sprintf("127.0.0.1:%d", port),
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

	log.Infof("Control server running at %s", srv.Addr)

	return srv.ListenAndServe()
}
