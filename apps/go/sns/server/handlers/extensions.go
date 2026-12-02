package handlers

import (
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/sns"
)

// The /opensns/v1 extension API (JSON):
//
// Device API — authenticated by an app key (X-OpenSNS-App-Key header), for
// mobile and web apps that must not hold AWS credentials:
//
//	GET    /opensns/v1/device/config                       applications + allowed topics
//	POST   /opensns/v1/device/register                     create/update the device endpoint
//	POST   /opensns/v1/device/subscriptions                subscribe the device to a topic
//	DELETE /opensns/v1/device/subscriptions                unsubscribe
//	POST   /opensns/v1/device/subscriptions/list           list the device subscriptions
//	POST   /opensns/v1/device/deregister                   delete the device endpoint
//
// Server API — SigV4 (and OpenIAM) like the SNS actions:
//
//	POST   /opensns/v1/users/{userId}/publish              publish to every device of a user
//	GET    /opensns/v1/users/{userId}/endpoints            list a user's devices
//	GET    /opensns/v1/deliveries                          delivery log
//	POST   /opensns/v1/appkeys/{id}/usertoken              mint a user token (dev/testing)
//
// Public: GET /opensns/v1/signing-cert.pem (message signature certificate).

// AppKeyHeader carries the app key of device API requests.
const AppKeyHeader = "X-OpenSNS-App-Key"

func (h *Handler) registerExtensions() {
	h.ext.HandleFunc("GET "+sns.SigningCertPath, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/x-pem-file")
		_, _ = w.Write(h.engine.SigningCertificate())
	})

	h.ext.HandleFunc("OPTIONS "+DevicePrefix, h.cors(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	h.ext.HandleFunc("GET "+DevicePrefix+"config", h.device(h.deviceConfig))
	h.ext.HandleFunc("POST "+DevicePrefix+"register", h.device(h.deviceRegister))
	h.ext.HandleFunc("POST "+DevicePrefix+"subscriptions", h.device(h.deviceSubscribe))
	h.ext.HandleFunc("DELETE "+DevicePrefix+"subscriptions", h.device(h.deviceUnsubscribe))
	h.ext.HandleFunc("POST "+DevicePrefix+"subscriptions/list", h.device(h.deviceSubscriptions))
	h.ext.HandleFunc("POST "+DevicePrefix+"deregister", h.device(h.deviceDeregister))

	h.ext.HandleFunc("POST "+ExtensionPrefix+"users/{userId}/publish", h.extJSON(h.publishToUser))
	h.ext.HandleFunc("GET "+ExtensionPrefix+"users/{userId}/endpoints", h.extJSON(h.userEndpoints))
	h.ext.HandleFunc("GET "+ExtensionPrefix+"deliveries", h.extJSON(h.deliveries))
	h.ext.HandleFunc("POST "+ExtensionPrefix+"appkeys/{id}/usertoken", h.extJSON(h.mintUserToken))
	h.ext.HandleFunc(ExtensionPrefix+"{rest...}", func(w http.ResponseWriter, _ *http.Request) {
		writeExtError(w, &sns.Error{Code: "NotFound", Message: "Unknown OpenSNS extension route", Status: http.StatusNotFound})
	})
}

func writeExtJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeExtError(w http.ResponseWriter, err error) {
	e := sns.AsError(err)
	WriteExtError(w, e.Status, e.Code, e.Message)
}

// WriteExtError writes an extension API error ({"code", "message"}).
func WriteExtError(w http.ResponseWriter, status int, code, message string) {
	writeExtJSON(w, status, map[string]string{"code": code, "message": message})
}

func decodeBody(w http.ResponseWriter, r *http.Request, v any) error {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		return &sns.Error{Code: "InvalidParameter", Message: "failed to read request body", Status: http.StatusBadRequest}
	}
	if len(body) == 0 {
		return nil
	}
	if err := json.Unmarshal(body, v); err != nil {
		return &sns.Error{Code: "InvalidParameter", Message: "invalid JSON body: " + err.Error(), Status: http.StatusBadRequest}
	}
	return nil
}

func (h *Handler) extJSON(fn func(w http.ResponseWriter, r *http.Request) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		out, err := fn(w, r)
		if err != nil {
			observeRequest("ext:"+r.Pattern, "error")
			writeExtError(w, err)
			return
		}
		observeRequest("ext:"+r.Pattern, "success")
		writeExtJSON(w, http.StatusOK, out)
	}
}

func (h *Handler) originAllowed(origin string) bool {
	return len(h.opts.CORSAllowedOrigins) == 0 || slices.Contains(h.opts.CORSAllowedOrigins, origin)
}

func (h *Handler) cors(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if origin := r.Header.Get("Origin"); origin != "" && h.originAllowed(origin) {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Vary", "Origin")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, "+AppKeyHeader)
			w.Header().Set("Access-Control-Max-Age", "600")
		}
		next(w, r)
	}
}

type deviceHandler func(w http.ResponseWriter, r *http.Request, c *sns.DeviceClient) (any, error)

func (h *Handler) device(fn deviceHandler) http.HandlerFunc {
	return h.cors(h.extJSON(func(w http.ResponseWriter, r *http.Request) (any, error) {
		c, err := h.engine.AuthenticateAppKey(r.Header.Get(AppKeyHeader))
		if err != nil {
			return nil, err
		}
		return fn(w, r, c)
	}))
}

// DeviceConfig is the response of GET /opensns/v1/device/config.
type DeviceConfig struct {
	Applications []sns.DeviceApplication `json:"applications"`
	Topics       []string                `json:"topics"`
}

func (h *Handler) deviceConfig(_ http.ResponseWriter, _ *http.Request, c *sns.DeviceClient) (any, error) {
	apps, topics := c.Config()
	if apps == nil {
		apps = []sns.DeviceApplication{}
	}
	if topics == nil {
		topics = []string{}
	}
	return DeviceConfig{Applications: apps, Topics: topics}, nil
}

// RegisterRequest is the body of POST /opensns/v1/device/register.
type RegisterRequest struct {
	PlatformApplicationArn string   `json:"platformApplicationArn"`
	Token                  string   `json:"token"`
	PreviousToken          string   `json:"previousToken,omitempty"`
	UserID                 string   `json:"userId,omitempty"`
	UserToken              string   `json:"userToken,omitempty"`
	CustomUserData         string   `json:"customUserData,omitempty"`
	Topics                 []string `json:"topics,omitempty"`
}

// RegisterResponse is the response of POST /opensns/v1/device/register.
type RegisterResponse struct {
	EndpointArn      string   `json:"endpointArn"`
	Enabled          bool     `json:"enabled"`
	UserID           string   `json:"userId,omitempty"`
	SubscriptionArns []string `json:"subscriptionArns"`
}

func (h *Handler) deviceRegister(w http.ResponseWriter, r *http.Request, c *sns.DeviceClient) (any, error) {
	var req RegisterRequest
	if err := decodeBody(w, r, &req); err != nil {
		return nil, err
	}
	ep, subs, err := c.Register(sns.RegisterInput{
		ApplicationARN: req.PlatformApplicationArn, Token: req.Token, PreviousToken: req.PreviousToken,
		UserID: req.UserID, UserToken: req.UserToken, CustomUserData: req.CustomUserData, Topics: req.Topics,
	})
	if err != nil {
		return nil, err
	}
	if subs == nil {
		subs = []string{}
	}
	return RegisterResponse{EndpointArn: ep.ARN, Enabled: ep.Enabled, UserID: ep.UserID, SubscriptionArns: subs}, nil
}

// DeviceRequest identifies a device: its endpoint ARN and current token
// (proof of ownership).
type DeviceRequest struct {
	EndpointArn string `json:"endpointArn"`
	Token       string `json:"token"`
	Topic       string `json:"topic,omitempty"`
}

func (h *Handler) deviceSubscribe(w http.ResponseWriter, r *http.Request, c *sns.DeviceClient) (any, error) {
	var req DeviceRequest
	if err := decodeBody(w, r, &req); err != nil {
		return nil, err
	}
	arn, err := c.Subscribe(req.EndpointArn, req.Token, req.Topic)
	if err != nil {
		return nil, err
	}
	return map[string]string{"subscriptionArn": arn}, nil
}

func (h *Handler) deviceUnsubscribe(w http.ResponseWriter, r *http.Request, c *sns.DeviceClient) (any, error) {
	var req DeviceRequest
	if err := decodeBody(w, r, &req); err != nil {
		return nil, err
	}
	return map[string]bool{"ok": true}, c.Unsubscribe(req.EndpointArn, req.Token, req.Topic)
}

func (h *Handler) deviceSubscriptions(w http.ResponseWriter, r *http.Request, c *sns.DeviceClient) (any, error) {
	var req DeviceRequest
	if err := decodeBody(w, r, &req); err != nil {
		return nil, err
	}
	topics, err := c.Subscriptions(req.EndpointArn, req.Token)
	if err != nil {
		return nil, err
	}
	if topics == nil {
		topics = []string{}
	}
	return map[string][]string{"topics": topics}, nil
}

func (h *Handler) deviceDeregister(w http.ResponseWriter, r *http.Request, c *sns.DeviceClient) (any, error) {
	var req DeviceRequest
	if err := decodeBody(w, r, &req); err != nil {
		return nil, err
	}
	return map[string]bool{"ok": true}, c.Deregister(req.EndpointArn, req.Token)
}

// UserPublishRequest is the body of POST /opensns/v1/users/{userId}/publish.
type UserPublishRequest struct {
	Message           string                     `json:"message"`
	Subject           string                     `json:"subject,omitempty"`
	MessageStructure  string                     `json:"messageStructure,omitempty"`
	MessageAttributes map[string]userPublishAttr `json:"messageAttributes,omitempty"`
}

type userPublishAttr struct {
	DataType    string `json:"dataType"`
	StringValue string `json:"stringValue"`
}

func (h *Handler) publishToUser(w http.ResponseWriter, r *http.Request) (any, error) {
	var req UserPublishRequest
	if err := decodeBody(w, r, &req); err != nil {
		return nil, err
	}
	in := &sns.PublishInput{TargetUserID: r.PathValue("userId"), Message: req.Message, Subject: req.Subject, MessageStructure: req.MessageStructure}
	if len(req.MessageAttributes) > 0 {
		in.Attributes = map[string]sns.MessageAttribute{}
		for k, a := range req.MessageAttributes {
			in.Attributes[k] = sns.MessageAttribute{DataType: a.DataType, StringValue: a.StringValue}
		}
	}
	out, err := h.engine.Publish(in)
	if err != nil {
		return nil, err
	}
	return map[string]any{"messageId": out.MessageID, "deliveries": out.Deliveries}, nil
}

type endpointView struct {
	EndpointArn            string            `json:"endpointArn"`
	PlatformApplicationArn string            `json:"platformApplicationArn"`
	Attributes             map[string]string `json:"attributes"`
	DisabledReason         string            `json:"disabledReason,omitempty"`
}

func (h *Handler) userEndpoints(_ http.ResponseWriter, r *http.Request) (any, error) {
	eps, err := h.engine.UserEndpoints(r.PathValue("userId"))
	if err != nil {
		return nil, err
	}
	out := []endpointView{}
	for _, ep := range eps {
		out = append(out, endpointView{EndpointArn: ep.ARN, PlatformApplicationArn: ep.ApplicationARN, Attributes: ep.Attributes(), DisabledReason: ep.DisabledReason})
	}
	return map[string]any{"endpoints": out}, nil
}

func (h *Handler) deliveries(_ http.ResponseWriter, r *http.Request) (any, error) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	recs, err := h.engine.DeliveryLog(sns.LogFilter{
		MessageID: q.Get("messageId"), TopicARN: q.Get("topicArn"), Endpoint: q.Get("endpointArn"),
		UserID: q.Get("userId"), Status: q.Get("status"), Limit: limit,
	})
	if err != nil {
		return nil, err
	}
	if recs == nil {
		recs = []*sns.DeliveryRecord{}
	}
	return map[string]any{"deliveries": recs, "pending": h.engine.PendingDeliveries()}, nil
}

func (h *Handler) mintUserToken(w http.ResponseWriter, r *http.Request) (any, error) {
	var req struct {
		UserID     string `json:"userId"`
		TTLSeconds int    `json:"ttlSeconds"`
	}
	if err := decodeBody(w, r, &req); err != nil {
		return nil, err
	}
	if strings.TrimSpace(req.UserID) == "" {
		return nil, &sns.Error{Code: "InvalidParameter", Message: "userId is required", Status: http.StatusBadRequest}
	}
	tok, err := h.engine.AppKeyUserToken(r.PathValue("id"), req.UserID, time.Duration(req.TTLSeconds)*time.Second)
	if err != nil {
		return nil, err
	}
	return map[string]string{"userId": req.UserID, "userToken": tok}, nil
}
