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
