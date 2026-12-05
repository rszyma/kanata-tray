package controlserver

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/labstack/gommon/log"

	"github.com/rszyma/kanata-tray/supervisor"
)

// One line of `/events`. The first line holds only Snapshot, the following ones only an event.
type StreamItem struct {
	Snapshot *Snapshot `json:"snapshot,omitempty"`
	supervisor.Event
}

type Snapshot struct {
	Presets []supervisor.PresetInfo `json:"presets"`
}

func (h handlers) notFound(w http.ResponseWriter, r *http.Request) (*struct{}, string, error) {
	return nil, "", fmt.Errorf("unrecognized command / invalid request path")
}

func (h handlers) stopSpecific(w http.ResponseWriter, r *http.Request) (*struct{}, string, error) {
	presetName := presetParam(r)
	err := h.sup.StopPreset(presetName)
	if err != nil {
		return nil, "", fmt.Errorf("StopPreset: %v", err)
	}
	return nil, "", nil
}

func (h handlers) stopAll(w http.ResponseWriter, r *http.Request) (*struct{}, string, error) {
	err := h.sup.StopAllPresets()
	if err != nil {
		return nil, "", fmt.Errorf("StopAllPresets: %v", err)
	}
	return nil, "", nil
}

func (h handlers) startSpecific(w http.ResponseWriter, r *http.Request) (*struct{}, string, error) {
	presetName := presetParam(r)
	err := h.sup.StartPreset(presetName)
	if err != nil {
		return nil, "", fmt.Errorf("StartPreset: %v", err)
	}
	return nil, "", nil
}

func (h handlers) startAllDefault(w http.ResponseWriter, r *http.Request) (*struct{}, string, error) {
	err := h.sup.StartAllDefaultPresets()
	if err != nil {
		return nil, "", fmt.Errorf("StartAllDefaultPresets: %v", err)
	}
	return nil, "", nil
}

func (h handlers) toggleSpecific(w http.ResponseWriter, r *http.Request) (*struct{}, string, error) {
	presetName := presetParam(r)
	msg, err := h.sup.TogglePreset(presetName)
	if err != nil {
		return nil, "", fmt.Errorf("TogglePreset: %v", err)
	}
	return nil, msg, nil
}

func (h handlers) toggleAllDefault(w http.ResponseWriter, r *http.Request) (*struct{}, string, error) {
	msg, err := h.sup.ToggleAllDefaultPresets()
	if err != nil {
		return nil, "", fmt.Errorf("ToggleAllDefaultPresets: %v", err)
	}
	return nil, msg, nil
}

// Streams a snapshot and then the events as newline-delimited JSON, until the client disconnects
// or the supervisor drops the subscription.
func (h handlers) events(w http.ResponseWriter, r *http.Request) {
	rc := http.NewResponseController(w)
	if err := rc.SetWriteDeadline(time.Time{}); err != nil {
		log.Warnf("events: can't disable the write deadline: %v", err)
	}
	snapshot, events, unsubscribe := h.sup.Subscribe()
	defer unsubscribe()

	w.Header().Set("Content-Type", "application/x-ndjson")
	enc := json.NewEncoder(w)
	write := func(item StreamItem) bool {
		if err := enc.Encode(item); err != nil {
			return false
		}
		return rc.Flush() == nil
	}
	if !write(StreamItem{Snapshot: &Snapshot{Presets: snapshot}}) {
		return
	}
	for {
		select {
		case <-r.Context().Done():
			return
		case ev, ok := <-events:
			if !ok || !write(StreamItem{Event: ev}) {
				return
			}
		}
	}
}

func (h handlers) kanataLog(w http.ResponseWriter, r *http.Request) {
	path, err := h.sup.KanataLogFile(presetParam(r))
	var content []byte
	if err == nil {
		content, err = os.ReadFile(path)
	}
	if err != nil {
		WrapGenericResp(func(http.ResponseWriter, *http.Request) (*struct{}, string, error) {
			return nil, "", err
		})(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Write(content)
}

func (h handlers) kanataLogDisabled(w http.ResponseWriter, r *http.Request) (*struct{}, string, error) {
	return nil, "", errors.New("serving kanata logs is disabled; set `serve_kanata_logs = true` in [general]")
}
