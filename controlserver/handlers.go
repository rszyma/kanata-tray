package controlserver

import (
	"fmt"
	"net/http"
)

func (h handlers) notFound(w http.ResponseWriter, r *http.Request) (*struct{}, string, error) {
	return nil, "", fmt.Errorf("unrecognized command / invalid request path")
}

func (h handlers) stopSpecific(w http.ResponseWriter, r *http.Request) (*struct{}, string, error) {
	presetName := presetParam(r)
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
	presetName := presetParam(r)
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
	presetName := presetParam(r)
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
