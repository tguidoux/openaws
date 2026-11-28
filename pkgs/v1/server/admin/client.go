package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Client calls the admin API of one service. It is used by the openaws CLI
// and the console.
type Client struct {
	// BaseURL is the service API endpoint, e.g. "http://localhost:9324".
	BaseURL string
	// Token is the admin bearer token.
	Token string
	// HTTP is the HTTP client (defaults to a client with a 10s timeout).
	HTTP *http.Client
}

// NewClient creates a client for the service at baseURL.
func NewClient(baseURL, token string) *Client {
	return &Client{BaseURL: strings.TrimRight(baseURL, "/"), Token: token, HTTP: &http.Client{Timeout: 10 * time.Second}}
}

// Info returns the service identity.
func (c *Client) Info(ctx context.Context) (*Info, error) {
	var out Info
	return &out, c.do(ctx, http.MethodGet, "info", nil, &out)
}

// ListCredentials returns the service credentials (without secrets).
func (c *Client) ListCredentials(ctx context.Context) ([]Credential, error) {
	var out []Credential
	return out, c.do(ctx, http.MethodGet, "credentials", nil, &out)
}

// CreateCredential creates (or imports, when keys are set) a credential. The
// returned credential includes the secret access key.
func (c *Client) CreateCredential(ctx context.Context, req CreateRequest) (*Credential, error) {
	var out Credential
	return &out, c.do(ctx, http.MethodPost, "credentials", req, &out)
}

// DeleteCredential deletes the credential with the given ID.
func (c *Client) DeleteCredential(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "credentials/"+id, nil, nil)
}

// StatusError is returned for non-2xx responses.
type StatusError struct {
	Status  int
	Message string
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("%v: HTTP %d: %s", ErrStatus, e.Status, e.Message)
}

// Unwrap lets errors.Is(err, ErrStatus) match.
func (e *StatusError) Unwrap() error { return ErrStatus }

func (c *Client) do(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+PathPrefix+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	httpClient := c.HTTP
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		var e errorBody
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		if json.Unmarshal(data, &e) != nil || e.Error == "" {
			e.Error = strings.TrimSpace(string(data))
		}
		return &StatusError{Status: resp.StatusCode, Message: e.Error}
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}
