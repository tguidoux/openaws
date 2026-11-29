package handlers

import (
	"net/http"
	"strconv"
)

func (h *Handler) registerAppConfigData() {
	h.raw("POST /configurationsessions", "StartConfigurationSession", h.startSession)
	h.raw("GET /configuration", "GetLatestConfiguration", h.getLatestConfiguration)
}

func (h *Handler) startSession(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		ApplicationIdentifier                string
		EnvironmentIdentifier                string
		ConfigurationProfileIdentifier       string
		RequiredMinimumPollIntervalInSeconds int
	}
	if err := decodeJSON(r, &in); err != nil {
		return err
	}
	if in.ApplicationIdentifier == "" || in.EnvironmentIdentifier == "" || in.ConfigurationProfileIdentifier == "" {
		return badRequest("ApplicationIdentifier, EnvironmentIdentifier and ConfigurationProfileIdentifier are required")
	}
	token, err := h.engine.StartConfigurationSession(in.ApplicationIdentifier, in.EnvironmentIdentifier,
		in.ConfigurationProfileIdentifier, in.RequiredMinimumPollIntervalInSeconds)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, map[string]string{"InitialConfigurationToken": token})
	return nil
}

func (h *Handler) getLatestConfiguration(w http.ResponseWriter, r *http.Request) error {
	token := r.URL.Query().Get("configuration_token")
	if token == "" {
		return badRequest("configuration_token is required")
	}
	cfg, err := h.engine.GetLatestConfiguration(token)
	if err != nil {
		return err
	}
	hdr := w.Header()
	hdr.Set("Next-Poll-Configuration-Token", cfg.NextPollConfigurationToken)
	hdr.Set("Next-Poll-Interval-In-Seconds", strconv.Itoa(cfg.NextPollIntervalInSeconds))
	if cfg.VersionLabel != "" {
		hdr.Set("Version-Label", cfg.VersionLabel)
	}
	outcome := "unchanged"
	if len(cfg.Configuration) > 0 {
		outcome = "changed"
		hdr.Set("Content-Type", cfg.ContentType)
	}
	configurationPollsTotal.WithLabelValues("appconfigdata", outcome).Inc()
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(cfg.Configuration)
	return nil
}
