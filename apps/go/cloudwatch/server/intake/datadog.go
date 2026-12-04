package intake

import (
	"errors"
	"net/http"
	"strings"

	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/ingest/datadog"
	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/model"
)

// ddAPIKey returns the Datadog API key of a request: the DD-API-KEY header,
// then the api_key query parameter (used by older clients and the agent's
// v1 endpoints).
func ddAPIKey(r *http.Request) string {
	if k := r.Header.Get("DD-API-KEY"); k != "" {
		return k
	}
	return r.URL.Query().Get("api_key")
}

func registerDatadog(mux *http.ServeMux, opts Options) {
	conv := datadog.Converter{Namespace: opts.DatadogNamespace}

	// Key validation (the agent calls it at startup).
	mux.HandleFunc("GET /api/v1/validate", func(w http.ResponseWriter, r *http.Request) {
		if _, _, err := opts.Auth.Request(r, WriteAction, false, ddAPIKey(r)); err != nil {
			observe(Datadog, "unauthorized")
			writeJSON(w, http.StatusForbidden, map[string]any{"valid": false, "errors": []string{"Forbidden"}})
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"valid": true})
	})

	series := func(convert func(body []byte, r *http.Request) ([]model.Datum, error)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			r, account, err := opts.Auth.Request(r, WriteAction, false, ddAPIKey(r))
			if err != nil {
				observe(Datadog, "unauthorized")
				writeJSON(w, http.StatusForbidden, map[string]any{"errors": []string{"Forbidden"}})
				return
			}
			body, err := readBody(r, opts.MaxBodyBytes, opts.MaxDecompressedBytes)
			if err != nil {
				status := http.StatusBadRequest
				if errors.Is(err, errTooLarge) {
					status = http.StatusRequestEntityTooLarge
				}
				observe(Datadog, "invalid")
				writeJSON(w, status, map[string]any{"errors": []string{err.Error()}})
				return
			}
			data, err := convert(body, r)
			if err != nil {
				observe(Datadog, "invalid")
				writeJSON(w, http.StatusBadRequest, map[string]any{"errors": []string{err.Error()}})
				return
			}
			if _, err := opts.Sink.Store(r.Context(), Datadog, account, data); err != nil {
				observe(Datadog, "error")
				opts.Sink.Log.Errorf("datadog intake: storing %d points: %v", len(data), err)
				writeJSON(w, http.StatusInternalServerError, map[string]any{"errors": []string{"internal error"}})
				return
			}
			observe(Datadog, "success")
			// The v2 API answers 202 with an empty error list, v1 with {"status":"ok"}.
			if strings.HasPrefix(r.URL.Path, "/api/v2/") {
				writeJSON(w, http.StatusAccepted, map[string]any{"errors": []string{}})
				return
			}
			writeJSON(w, http.StatusAccepted, map[string]string{"status": "ok"})
		}
	}

	mux.HandleFunc("POST /api/v1/series", series(func(b []byte, _ *http.Request) ([]model.Datum, error) {
		return conv.V1Series(b)
	}))
	mux.HandleFunc("POST /api/v2/series", series(func(b []byte, r *http.Request) ([]model.Datum, error) {
		if isProtobuf(r) {
			return conv.V2SeriesProto(b)
		}
		return conv.V2SeriesJSON(b)
	}))
	mux.HandleFunc("POST /api/v1/distribution_points", series(func(b []byte, _ *http.Request) ([]model.Datum, error) {
		return conv.DistributionPoints(b)
	}))
	mux.HandleFunc("POST /api/beta/sketches", series(func(b []byte, _ *http.Request) ([]model.Datum, error) {
		return conv.Sketches(b)
	}))

	// Agent endpoints that carry no metrics: accepted and discarded so the
	// agent does not retry or log errors.
	discard := func(w http.ResponseWriter, r *http.Request) {
		r, _, err := opts.Auth.Request(r, WriteAction, false, ddAPIKey(r))
		if err != nil {
			observe(Datadog, "unauthorized")
			writeJSON(w, http.StatusForbidden, map[string]any{"errors": []string{"Forbidden"}})
			return
		}
		_, _ = readBody(r, opts.MaxBodyBytes, opts.MaxDecompressedBytes)
		observe(Datadog, "discarded")
		writeJSON(w, http.StatusAccepted, map[string]string{"status": "ok"})
	}
	for _, p := range []string{"/api/v1/check_run", "/intake/", "/api/v1/metadata", "/api/v2/host_metadata",
		"/api/v1/events", "/api/v2/events"} {
		mux.HandleFunc("POST "+p, discard)
	}
}

func isProtobuf(r *http.Request) bool {
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	return strings.Contains(ct, "protobuf") || strings.Contains(ct, "x-protobuf")
}
