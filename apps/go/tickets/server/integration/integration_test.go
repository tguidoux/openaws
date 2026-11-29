// Package integration exercises the OpenTickets API end to end over HTTP:
// SigV4-signed AWS JSON 1.1 requests through the shared auth middleware,
// the action handler and the engine, with member resolution from the
// signing access key.
package integration

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/apps/go/tickets/server/handlers"
	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv/memory"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/server/middleware"
	"github.com/tguidoux/openaws/pkgs/v1/tickets"
	"github.com/tguidoux/openaws/pkgs/v1/tickets/types"
)

const region = "us-east-1"

type client struct {
	t        *testing.T
	endpoint string
	key      string
	secret   string
}

func newServer(t *testing.T) (string, credentials.CredentialStore) {
	t.Helper()
	log := logger.New("test", logger.UncontextualLoggerType, slog.LevelError)
	creds := credentials.NewMemoryCredentialStore()
	engine := tickets.New(memory.New(), tickets.Options{Account: types.Account{Region: region, AccountID: "123456789012"}})
	auth := middleware.Auth(middleware.AuthOptions{
		CredStore: creds, Service: types.ServiceName, ExpectedRegion: region, StrictSigV4Checks: true, Log: log,
		WriteError: func(w http.ResponseWriter, code, message string) {
			w.Header().Set("Content-Type", types.JSONContentType)
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"__type": code, "message": message})
		},
		WithCredential: func(ctx context.Context, c *credentials.Credential) context.Context {
			return types.WithCaller(ctx, types.Caller{AccessKeyID: c.AccessKeyID})
		},
	})
	srv := httptest.NewServer(auth(handlers.NewHandler(engine, log)))
	t.Cleanup(srv.Close)
	return srv.URL, creds
}

// do sends a SigV4-signed AWS JSON 1.1 request and decodes the response.
func (c *client) do(action string, in any) (int, map[string]any) {
	c.t.Helper()
	body, err := json.Marshal(in)
	require.NoError(c.t, err)
	req, err := http.NewRequest(http.MethodPost, c.endpoint+"/", bytes.NewReader(body))
	require.NoError(c.t, err)
	req.Header.Set("Content-Type", types.JSONContentType)
	req.Header.Set("X-Amz-Target", types.TargetPrefix+action)
	if c.key != "" {
		sign(req, body, c.key, c.secret, time.Now().UTC())
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(c.t, err)
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	out := map[string]any{}
	_ = json.Unmarshal(data, &out)
	return resp.StatusCode, out
}

func (c *client) must(action string, in any) map[string]any {
	c.t.Helper()
	status, out := c.do(action, in)
	require.Equal(c.t, http.StatusOK, status, "%s: %v", action, out)
	return out
}

// sign adds AWS Signature Version 4 headers (the algorithm of the AWS SDKs).
func sign(req *http.Request, body []byte, key, secret string, now time.Time) {
	amzDate := now.Format("20060102T150405Z")
	date := now.Format("20060102")
	payloadHash := hashHex(body)
	req.Header.Set("X-Amz-Date", amzDate)
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)
	host := req.URL.Host
	signed := []string{"content-type", "host", "x-amz-content-sha256", "x-amz-date", "x-amz-target"}
	values := map[string]string{
		"content-type": req.Header.Get("Content-Type"), "host": host,
		"x-amz-content-sha256": payloadHash, "x-amz-date": amzDate, "x-amz-target": req.Header.Get("X-Amz-Target"),
	}
	var canonHeaders strings.Builder
	for _, h := range signed {
		canonHeaders.WriteString(h + ":" + values[h] + "\n")
	}
	canonical := strings.Join([]string{req.Method, "/", "", canonHeaders.String(), strings.Join(signed, ";"), payloadHash}, "\n")
	scope := date + "/" + region + "/" + types.ServiceName + "/aws4_request"
	toSign := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + scope + "\n" + hashHex([]byte(canonical))
	k := hmacSHA256([]byte("AWS4"+secret), date)
	k = hmacSHA256(k, region)
	k = hmacSHA256(k, types.ServiceName)
	k = hmacSHA256(k, "aws4_request")
	sig := hex.EncodeToString(hmacSHA256(k, toSign))
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+key+"/"+scope+", SignedHeaders="+strings.Join(signed, ";")+", Signature="+sig)
}

func hashHex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func hmacSHA256(key []byte, data string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(data))
	return m.Sum(nil)
}

func field(m map[string]any, path ...string) string {
	var cur any = m
	for _, p := range path {
		cur = cur.(map[string]any)[p]
	}
	s, _ := cur.(string)
	return s
}

func TestSignedEndToEnd(t *testing.T) {
	endpoint, creds := newServer(t)
	admin, err := creds.Create("admin", region, "123456789012")
	require.NoError(t, err)
	guest, err := creds.Create("guest", region, "123456789012")
	require.NoError(t, err)
	api := &client{t: t, endpoint: endpoint, key: admin.AccessKeyID, secret: admin.SecretAccessKey}

	status, out := (&client{t: t, endpoint: endpoint}).do("ListWorkspaces", map[string]any{})
	assert.Equal(t, http.StatusBadRequest, status)
	assert.Equal(t, "MissingAuthenticationTokenException", out["__type"])
	status, _ = (&client{t: t, endpoint: endpoint, key: admin.AccessKeyID, secret: "wrong"}).do("ListWorkspaces", map[string]any{})
	assert.Equal(t, http.StatusBadRequest, status)

	ws := field(api.must("CreateWorkspace", map[string]any{"Name": "Acme", "ClientToken": "t1"}), "Workspace", "WorkspaceId")
	again := field(api.must("CreateWorkspace", map[string]any{"Name": "Acme", "ClientToken": "t1"}), "Workspace", "WorkspaceId")
	assert.Equal(t, ws, again, "ClientToken makes CreateWorkspace idempotent")

	adminMember := field(api.must("CreateMember", map[string]any{"WorkspaceId": ws, "Email": "ada@acme.dev", "Role": "ADMIN", "Principal": admin.AccessKeyID}), "Member", "MemberId")
	api.must("CreateMember", map[string]any{"WorkspaceId": ws, "Email": "guest@acme.dev", "Role": "GUEST", "Principal": guest.AccessKeyID})
	team := field(api.must("CreateTeam", map[string]any{"WorkspaceId": ws, "Key": "ENG", "Name": "Engineering"}), "Team", "TeamId")

	issue := api.must("CreateIssue", map[string]any{"TeamId": team, "Title": "Signed issue", "Priority": "HIGH"})
	assert.Equal(t, "ENG-1", field(issue, "Issue", "Identifier"))
	assert.Equal(t, adminMember, field(issue, "Issue", "CreatorId"), "the signing access key acts as its member")
	arn := field(issue, "Issue", "Arn")
	assert.True(t, strings.HasPrefix(arn, "arn:aws:tickets:us-east-1:123456789012:issue/"))

	api.must("TagResource", map[string]any{"ResourceArn": arn, "Tags": []map[string]string{{"Key": "team", "Value": "eng"}}})
	tags := api.must("ListTagsForResource", map[string]any{"ResourceArn": arn})
	assert.Len(t, tags["Tags"], 1)

	guestAPI := &client{t: t, endpoint: endpoint, key: guest.AccessKeyID, secret: guest.SecretAccessKey}
	status, out = guestAPI.do("CreateLabel", map[string]any{"WorkspaceId": ws, "Name": "Nope"})
	assert.Equal(t, http.StatusForbidden, status)
	assert.Equal(t, "AccessDeniedException", out["__type"])
	guestAPI.must("CreateComment", map[string]any{"IssueId": "ENG-1", "Body": "Guests can comment"})

	list := api.must("ListIssues", map[string]any{"WorkspaceId": ws, "Filter": map[string]any{"Priorities": []string{"HIGH"}}, "Query": "signed"})
	assert.Len(t, list["Issues"], 1)
	events := api.must("ListIssueEvents", map[string]any{"IssueId": "ENG-1"})
	assert.NotEmpty(t, events["Events"])

}
