// Package httputil writes the JSON envelopes every API handler shares:
// {"data": ...} on success, {"error": ...} (plus "fields") on failure.
package httputil

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
)

func writeEnvelope(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(body); err != nil {
		slog.Error("httputil: write response", "error", err)
	}
}

// WriteJSON writes {"data": data}.
func WriteJSON(w http.ResponseWriter, status int, data any) {
	writeEnvelope(w, status, map[string]any{"data": data})
}

// WriteError writes {"error": message}.
func WriteError(w http.ResponseWriter, status int, message string) {
	writeEnvelope(w, status, map[string]any{"error": message})
}

// WriteFieldErrors writes {"error": "validation failed", "fields": {...}}.
func WriteFieldErrors(w http.ResponseWriter, status int, fields map[string]string) {
	writeEnvelope(w, status, map[string]any{"error": "validation failed", "fields": fields})
}

// DecodeJSON decodes the body into dst, rejecting unknown fields. On failure it
// writes 400 (413 when the body cap set by middleware.MaxBody was hit) and
// returns false, so handlers can `if !DecodeJSON(w, r, &req) { return }`.
func DecodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			WriteError(w, http.StatusRequestEntityTooLarge, "Request body is too large.")
			return false
		}
		if errors.Is(err, io.EOF) {
			WriteError(w, http.StatusBadRequest, "Request body is required.")
			return false
		}
		WriteError(w, http.StatusBadRequest, "Invalid request body.")
		return false
	}
	return true
}
