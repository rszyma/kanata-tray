package controlserver

import (
	"fmt"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/labstack/gommon/log"
	applib "github.com/rszyma/kanata-tray/app"
)

// All possible status codes: 200, 400, 500

type handlers struct {
	app *applib.SystrayApp
}

func RunControlServer(app *applib.SystrayApp, port int) error {
	h := handlers{app: app}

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

	log.Infof("Control server running at %s", srv.Addr)

	return srv.ListenAndServe()
}

func (h handlers) notFound(w http.ResponseWriter, r *http.Request) (*struct{}, string, error) {
	return nil, "", fmt.Errorf("unrecognized command / invalid request path")
}

func (h handlers) stopSpecific(w http.ResponseWriter, r *http.Request) (*struct{}, string, error) {
	presetName := chi.URLParam(r, "preset_name")
	err := h.app.StopPreset(presetName)
	if err != nil {
		return nil, "", fmt.Errorf("app.StopPreset: %v", err)
	}
	return nil, "", nil
}

func (h handlers) stopAll(w http.ResponseWriter, r *http.Request) (*struct{}, string, error) {
	err := h.app.StopAllPresets()
	if err != nil {
		return nil, "", fmt.Errorf("app.StopAllPresets: %v", err)
	}
	return nil, "", nil
}

func (h handlers) startSpecific(w http.ResponseWriter, r *http.Request) (*struct{}, string, error) {
	presetName := chi.URLParam(r, "preset_name")
	err := h.app.StartPreset(presetName)
	if err != nil {
		return nil, "", fmt.Errorf("app.StartPreset: %v", err)
	}
	return nil, "", nil
}

func (h handlers) startAllDefault(w http.ResponseWriter, r *http.Request) (*struct{}, string, error) {
	err := h.app.StartAllDefaultPresets()
	if err != nil {
		return nil, "", fmt.Errorf("app.StartAllDefaultPresets: %v", err)
	}
	return nil, "", nil
}

func (h handlers) toggleSpecific(w http.ResponseWriter, r *http.Request) (*struct{}, string, error) {
	presetName := chi.URLParam(r, "preset_name")
	msg, err := h.app.TogglePreset(presetName)
	if err != nil {
		return nil, "", fmt.Errorf("app.TogglePreset: %v", err)
	}
	return nil, msg, nil
}

func (h handlers) toggleAllDefault(w http.ResponseWriter, r *http.Request) (*struct{}, string, error) {
	msg, err := h.app.ToggleAllDefaultPresets()
	if err != nil {
		return nil, "", fmt.Errorf("app.ToggleAllDefaultPresets: %v", err)
	}
	return nil, msg, nil
}
