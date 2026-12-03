package controlserver

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sync/atomic"

	"github.com/go-chi/chi/v5"
	"github.com/labstack/gommon/log"
)

type GenericResponse[T any] struct {
	IsSuccess bool
	Message   string `json:",omitempty"`
	Data      T      `json:",omitempty"`
}

func JsonMustMarshalIndent(data any) string {
	return string(JsonMustMarshalIndentB(data))
}

func JsonMustMarshalIndentB(data any) []byte {
	var j []byte
	var err error
	j, err = json.MarshalIndent(data, "", "  ")
	if err != nil {
		panic(fmt.Sprintf("JsonMustMarshal(%v), err: %v", data, err.Error()))
	}
	return j
}

var globalReqCount atomic.Int32

func WrapGenericResp[R any](
	fn func(w http.ResponseWriter, r *http.Request) (_ R, msg string, _ error),
) func(w http.ResponseWriter, r *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		reqCount := globalReqCount.Add(1)
		log.Debugf("[req=%d] request received: %s", reqCount, r.URL.Path)
		data, msg, err := fn(w, r)
		if err != nil {
			log.Warnf("[req=%d] request handling failed: %v", reqCount, err)
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprintf(w, "%s", JsonMustMarshalIndent(GenericResponse[R]{
				IsSuccess: false,
				Message:   err.Error(),
			}))
		} else {
			if msg == "" {
				msg = "OK"
			}
			fmt.Fprintf(w, "%s", JsonMustMarshalIndent(GenericResponse[R]{
				IsSuccess: true,
				Message:   msg,
				Data:      data,
			}))
		}
	}
}

// chi matches on RawPath when the path has escapes that don't round-trip (e.g. %2F).
func presetParam(r *http.Request) string {
	p := chi.URLParam(r, "preset_name")
	if r.URL.RawPath != "" {
		if unescaped, err := url.PathUnescape(p); err == nil {
			return unescaped
		}
	}
	return p
}
