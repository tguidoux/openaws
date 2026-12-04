package intake

import (
	"errors"
	"net/http"
	"strings"

	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/ingest/promrw"
)

// remoteWriteAccount authenticates a remote_write request: SigV4 (the
// Prometheus / Alloy sigv4 block), basic auth (username = access key ID,
// password = secret access key) or a bearer token (an API key).
func remoteWriteAccount(r *http.Request, auth *Authenticator) (*http.Request, string, error) {
	return auth.Request(r, WriteAction, true, OTLPKey(r.Header.Get))
}

func registerRemoteWrite(mux *http.ServeMux, opts Options) {
	conv := promrw.Converter{Namespace: opts.PrometheusNamespace}
	mux.HandleFunc("POST /api/v1/write", func(w http.ResponseWriter, r *http.Request) {
		r, account, err := remoteWriteAccount(r, opts.Auth)
		if err != nil {
			observe(RemoteWrite, "unauthorized")
			http.Error(w, err.Error(), http.StatusUnauthorized)
			return
		}
		if v := r.Header.Get("Content-Type"); v != "" && strings.Contains(v, "io.prometheus.write.v2") {
			observe(RemoteWrite, "invalid")
			http.Error(w, "remote write 2.0 is not supported; use protobuf_message: prometheus.WriteRequest", http.StatusUnsupportedMediaType)
			return
		}
		// remote_write bodies are snappy block-encoded (Content-Encoding: snappy);
		// the snappy layer is undone by promrw.Decompress, not readBody.
		if strings.EqualFold(r.Header.Get("Content-Encoding"), "snappy") {
			r.Header.Del("Content-Encoding")
		}
		raw, err := readBody(r, opts.MaxBodyBytes, opts.MaxDecompressedBytes)
		if err != nil {
			observe(RemoteWrite, "invalid")
			status := http.StatusBadRequest
			if errors.Is(err, errTooLarge) {
				status = http.StatusRequestEntityTooLarge
			}
			http.Error(w, err.Error(), status)
			return
		}
		msg, err := promrw.Decompress(raw)
		if err != nil {
			observe(RemoteWrite, "invalid")
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		res, err := conv.Convert(msg)
		if err != nil {
			observe(RemoteWrite, "invalid")
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if _, err := opts.Sink.Store(r.Context(), RemoteWrite, account, res.Data); err != nil {
			observe(RemoteWrite, "error")
			opts.Sink.Log.Errorf("remote_write intake: %v", err)
			// 5xx makes Prometheus retry.
			http.Error(w, "storage error", http.StatusInternalServerError)
			return
		}
		observe(RemoteWrite, "success")
		w.WriteHeader(http.StatusNoContent)
	})
}
