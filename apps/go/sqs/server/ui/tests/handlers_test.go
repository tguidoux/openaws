package ui_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	ui "github.com/tguidoux/openaws/apps/go/sqs/server/ui"
	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	sharedui "github.com/tguidoux/openaws/pkgs/v1/server/ui"
	"github.com/tguidoux/openaws/pkgs/v1/sqs/queue"
	"github.com/tguidoux/openaws/pkgs/v1/sqs/queue/store"
	"github.com/tguidoux/openaws/pkgs/v1/sqs/queue/store/memory"
	"github.com/tguidoux/openaws/pkgs/v1/sqs/queue/types"
)

func newTestManager() *queue.QueueManager {
	factory := func(queueName string, visibilityTimeout int, serverSecret []byte, cfg store.StoreConfig) (store.Store, error) {
		return memory.NewMemoryStore(queueName, visibilityTimeout, serverSecret, cfg), nil
	}
	return queue.NewQueueManager("localhost:9324", "000000000000", "us-east-1", []byte("test-secret"), factory, logger.New("test", logger.UncontextualLoggerType))
}

func newTestCredStore() credentials.CredentialStore {
	return credentials.NewMemoryCredentialStore()
}

func newTestServer() *ui.Server {
	log := logger.New("ui-test", logger.UncontextualLoggerType)
	return openUI(ui.NewServer(0, newTestManager(), newTestCredStore(), log, false, nil))
}

func newTestServerWithMetrics() *ui.Server {
	log := logger.New("ui-test", logger.UncontextualLoggerType)
	return openUI(ui.NewServer(0, newTestManager(), newTestCredStore(), log, true, nil))
}

func TestIndexPageEmptyQueues(t *testing.T) {
	srv := newTestServer()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	w := httptest.NewRecorder()

	srv.Handler().ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), "No queues yet.")
}

func TestIndexPageWithQueue(t *testing.T) {
	srv := newTestServer()
	// Create a queue via the manager
	manager := newTestManager()
	log := logger.New("ui-test", logger.UncontextualLoggerType)
	srv = openUI(ui.NewServer(0, manager, newTestCredStore(), log, false, nil))

	_, err := manager.CreateQueue("test-queue", nil)
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	w := httptest.NewRecorder()

	srv.Handler().ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), "test-queue")
	assert.Contains(t, w.Body.String(), "Standard")
}

func TestCreateQueueForm(t *testing.T) {
	srv := newTestServer()
	req := httptest.NewRequest(http.MethodGet, "/queues/new", nil)
	w := httptest.NewRecorder()

	srv.Handler().ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), "Create Queue")
	assert.Contains(t, w.Body.String(), "queueName")
}

func TestCreateQueuePOST(t *testing.T) {
	srv := newTestServer()
	form := "queueName=my-new-queue"
	req := httptest.NewRequest(http.MethodPost, "/queues/create", strings.NewReader(form))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "http://example.com")
	w := httptest.NewRecorder()

	srv.Handler().ServeHTTP(w, req)

	assert.Equal(t, http.StatusSeeOther, w.Code)
	assert.Contains(t, w.Header().Get("Location"), "/queues/my-new-queue")
}

func TestCreateFifoQueuePOST(t *testing.T) {
	srv := newTestServer()
	form := "queueName=my-fifo-queue.fifo&fifoQueue=on"
	req := httptest.NewRequest(http.MethodPost, "/queues/create", strings.NewReader(form))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "http://example.com")
	w := httptest.NewRecorder()

	srv.Handler().ServeHTTP(w, req)

	assert.Equal(t, http.StatusSeeOther, w.Code)
	assert.Contains(t, w.Header().Get("Location"), "/queues/my-fifo-queue.fifo")
}

func TestCreateFifoQueueMissingSuffix(t *testing.T) {
	srv := newTestServer()
	form := "queueName=bad-fifo&fifoQueue=on"
	req := httptest.NewRequest(http.MethodPost, "/queues/create", strings.NewReader(form))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "http://example.com")
	w := httptest.NewRecorder()

	srv.Handler().ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	body := w.Body.String()
	assert.Contains(t, body, `value="bad-fifo"`, "the submitted name is kept")
	assert.Contains(t, body, `aria-invalid="true"`)
	assert.Contains(t, body, `id="queueName-error"`)
	assert.Contains(t, body, "FIFO queue names must end with .fifo.")
	assert.Contains(t, body, `name="fifoQueue" id="fifoQueue" onchange="toggleFifoHint()" checked`)
}

func TestQueueDetailPage(t *testing.T) {
	manager := newTestManager()
	log := logger.New("ui-test", logger.UncontextualLoggerType)
	srv := openUI(ui.NewServer(0, manager, newTestCredStore(), log, false, nil))

	_, err := manager.CreateQueue("detail-queue", nil)
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodGet, "/queues/detail-queue", nil)
	w := httptest.NewRecorder()

	srv.Handler().ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), "detail-queue")
	assert.Contains(t, w.Body.String(), "Attributes")
	assert.Contains(t, w.Body.String(), "Send message")
}

func TestQueueDetailShowsHumanAttributeLabelsWithUnits(t *testing.T) {
	manager := newTestManager()
	log := logger.New("ui-test", logger.UncontextualLoggerType)
	srv := openUI(ui.NewServer(0, manager, newTestCredStore(), log, false, nil))

	attrs := queue.NewDefaultQueueAttributes()
	attrs.VisibilityTimeout = 60
	attrs.MaximumMessageSize = 262144
	_, err := manager.CreateQueue("units-queue", attrs)
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodGet, "/queues/units-queue", nil)
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)

	body := w.Body.String()
	assert.Contains(t, body, "Visibility timeout")
	assert.Contains(t, body, "VisibilityTimeout", "the API attribute name stays visible as a hint")
	assert.Contains(t, body, "60 seconds (1 minute)")
	assert.Contains(t, body, "262144 bytes (256 KiB)")
}

func TestQueueDetailNotFound(t *testing.T) {
	srv := newTestServer()
	req := httptest.NewRequest(http.MethodGet, "/queues/nonexistent", nil)
	w := httptest.NewRecorder()

	srv.Handler().ServeHTTP(w, req)

	assert.Equal(t, http.StatusNotFound, w.Code)
	assert.Contains(t, w.Body.String(), "Not found")
	assert.Contains(t, w.Body.String(), `Queue &#34;nonexistent&#34; does not exist.`, "the message names the queue")
	assert.NotContains(t, w.Body.String(), "Purge queue", "no action on a queue that does not exist")
}

func TestDeleteQueuePOST(t *testing.T) {
	manager := newTestManager()
	log := logger.New("ui-test", logger.UncontextualLoggerType)
	srv := openUI(ui.NewServer(0, manager, newTestCredStore(), log, false, nil))

	_, err := manager.CreateQueue("to-delete", nil)
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodPost, "/queues/to-delete/delete", nil)
	req.Header.Set("Origin", "http://example.com")
	w := httptest.NewRecorder()

	srv.Handler().ServeHTTP(w, req)

	assert.Equal(t, http.StatusSeeOther, w.Code)
	assert.Contains(t, w.Header().Get("Location"), "/?success=Queue+deleted")

	// Verify queue is gone
	_, err = manager.LookupQueue("to-delete")
	assert.Error(t, err)
}

func TestPurgeQueuePOST(t *testing.T) {
	manager := newTestManager()
	log := logger.New("ui-test", logger.UncontextualLoggerType)
	srv := openUI(ui.NewServer(0, manager, newTestCredStore(), log, false, nil))

	_, err := manager.CreateQueue("to-purge", nil)
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodPost, "/queues/to-purge/purge", nil)
	req.Header.Set("Origin", "http://example.com")
	w := httptest.NewRecorder()

	srv.Handler().ServeHTTP(w, req)

	assert.Equal(t, http.StatusSeeOther, w.Code)
	assert.Contains(t, w.Header().Get("Location"), "/queues/to-purge?success=Queue+purged")
}

func TestAPIQueuesEmpty(t *testing.T) {
	srv := newTestServer()
	req := httptest.NewRequest(http.MethodGet, "/api/queues", nil)
	w := httptest.NewRecorder()

	srv.Handler().ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "application/json", w.Header().Get("Content-Type"))

	var items []map[string]any
	err := json.Unmarshal(w.Body.Bytes(), &items)
	require.NoError(t, err)
	assert.Empty(t, items)
}

func TestAPIQueuesWithData(t *testing.T) {
	manager := newTestManager()
	log := logger.New("ui-test", logger.UncontextualLoggerType)
	srv := openUI(ui.NewServer(0, manager, newTestCredStore(), log, false, nil))

	_, err := manager.CreateQueue("api-queue", nil)
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodGet, "/api/queues", nil)
	w := httptest.NewRecorder()

	srv.Handler().ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var items []map[string]any
	err = json.Unmarshal(w.Body.Bytes(), &items)
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.Equal(t, "api-queue", items[0]["Name"])
}

func TestAPIQueueMessages(t *testing.T) {
	manager := newTestManager()
	log := logger.New("ui-test", logger.UncontextualLoggerType)
	srv := openUI(ui.NewServer(0, manager, newTestCredStore(), log, false, nil))

	_, err := manager.CreateQueue("msg-queue", nil)
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodGet, "/api/queues/msg-queue/messages", nil)
	w := httptest.NewRecorder()

	srv.Handler().ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "application/json", w.Header().Get("Content-Type"))

	var msgs []map[string]any
	err = json.Unmarshal(w.Body.Bytes(), &msgs)
	require.NoError(t, err)
	assert.Empty(t, msgs)
}

func TestStaticCSS(t *testing.T) {
	srv := newTestServer()
	req := httptest.NewRequest(http.MethodGet, "/static/style.css", nil)
	w := httptest.NewRecorder()

	srv.Handler().ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), "--bg")
}

func TestStaticJS(t *testing.T) {
	srv := newTestServer()
	req := httptest.NewRequest(http.MethodGet, "/static/app.js", nil)
	w := httptest.NewRecorder()

	srv.Handler().ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), "theme-toggle")
}

func TestIndexPageNotFound(t *testing.T) {
	srv := newTestServer()
	req := httptest.NewRequest(http.MethodGet, "/nonexistent-page", nil)
	w := httptest.NewRecorder()

	srv.Handler().ServeHTTP(w, req)

	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestMetricsPageDisabled(t *testing.T) {
	srv := newTestServer() // metricsEnabled = false
	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	w := httptest.NewRecorder()

	srv.Handler().ServeHTTP(w, req)

	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestMetricsPageEnabled(t *testing.T) {
	srv := newTestServerWithMetrics()
	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	w := httptest.NewRecorder()

	srv.Handler().ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), "Metrics")
	assert.Contains(t, w.Body.String(), "metrics-dashboard")
	assert.Contains(t, w.Body.String(), "Prometheus metrics")
}

func TestMetricsPageHasNavLink(t *testing.T) {
	srv := newTestServerWithMetrics()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	w := httptest.NewRecorder()

	srv.Handler().ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), `href="/metrics"`)
	assert.Contains(t, w.Body.String(), "Metrics")
}

func TestMetricsPageNoNavLinkWhenDisabled(t *testing.T) {
	srv := newTestServer() // metricsEnabled = false
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	w := httptest.NewRecorder()

	srv.Handler().ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.NotContains(t, w.Body.String(), `href="/metrics"`)
}

func TestAPIMetricsDisabled(t *testing.T) {
	srv := newTestServer()
	req := httptest.NewRequest(http.MethodGet, "/api/metrics", nil)
	w := httptest.NewRecorder()

	srv.Handler().ServeHTTP(w, req)

	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestAPIMetricsEnabled(t *testing.T) {
	srv := newTestServerWithMetrics()
	req := httptest.NewRequest(http.MethodGet, "/api/metrics", nil)
	w := httptest.NewRecorder()

	srv.Handler().ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "application/json", w.Header().Get("Content-Type"))

	// The shared API returns the list of gathered metric families.
	var families []map[string]any
	err := json.Unmarshal(w.Body.Bytes(), &families)
	require.NoError(t, err)
	for _, fam := range families {
		require.Contains(t, fam, "Name")
	}
}

// --- Credential tests ---

func TestCredentialsPageEmpty(t *testing.T) {
	srv := newTestServer()
	req := httptest.NewRequest(http.MethodGet, "/credentials", nil)
	w := httptest.NewRecorder()

	srv.Handler().ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), "No credentials found")
}

func TestCredentialsPageHasNavLink(t *testing.T) {
	srv := newTestServer()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	w := httptest.NewRecorder()

	srv.Handler().ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), `href="/credentials"`)
	assert.Contains(t, w.Body.String(), "Credentials")
}

func TestCreateCredentialPOST(t *testing.T) {
	srv := newTestServer()
	form := "label=test-cred&region=us-west-2&accountId=999999999999"
	req := httptest.NewRequest(http.MethodPost, "/credentials/create", strings.NewReader(form))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "http://example.com")
	w := httptest.NewRecorder()

	srv.Handler().ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	body := w.Body.String()
	assert.Contains(t, body, "Credential created")
	assert.Contains(t, body, "test-cred")
	assert.Contains(t, body, "us-west-2")
	assert.Contains(t, body, "999999999999")
	assert.Contains(t, body, "AKIA")
	assert.Contains(t, body, "export AWS_ACCESS_KEY_ID")
	assert.Contains(t, body, "export AWS_SECRET_ACCESS_KEY")
}

func TestCreateCredentialDefaultsRegionAndAccount(t *testing.T) {
	srv := newTestServer()
	form := "label=defaults-test"
	req := httptest.NewRequest(http.MethodPost, "/credentials/create", strings.NewReader(form))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "http://example.com")
	w := httptest.NewRecorder()

	srv.Handler().ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	body := w.Body.String()
	// Should default to the manager's region and account ID
	assert.Contains(t, body, "us-east-1")
	assert.Contains(t, body, "000000000000")
}

func TestDeleteCredentialPOST(t *testing.T) {
	credStore := newTestCredStore()
	manager := newTestManager()
	log := logger.New("ui-test", logger.UncontextualLoggerType)
	srv := openUI(ui.NewServer(0, manager, credStore, log, false, nil))

	// Create a credential first
	cred, err := credStore.Create("to-delete", "us-east-1", "123456789012")
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodPost, "/credentials/"+cred.ID+"/delete", nil)
	req.Header.Set("Origin", "http://example.com")
	w := httptest.NewRecorder()

	srv.Handler().ServeHTTP(w, req)

	assert.Equal(t, http.StatusSeeOther, w.Code)
	assert.Contains(t, w.Header().Get("Location"), "/credentials?success=Credential+deleted")

	// Verify credential is gone
	_, err = credStore.Get(cred.ID)
	assert.Error(t, err)
}

func TestAPICredentialsEmpty(t *testing.T) {
	srv := newTestServer()
	req := httptest.NewRequest(http.MethodGet, "/api/credentials", nil)
	w := httptest.NewRecorder()

	srv.Handler().ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "application/json", w.Header().Get("Content-Type"))

	var items []map[string]any
	err := json.Unmarshal(w.Body.Bytes(), &items)
	require.NoError(t, err)
	assert.Empty(t, items)
}

func TestAPICredentialsWithData(t *testing.T) {
	credStore := newTestCredStore()
	manager := newTestManager()
	log := logger.New("ui-test", logger.UncontextualLoggerType)
	srv := openUI(ui.NewServer(0, manager, credStore, log, false, nil))

	_, err := credStore.Create("api-test", "eu-west-1", "555555555555")
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodGet, "/api/credentials", nil)
	w := httptest.NewRecorder()

	srv.Handler().ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var items []map[string]any
	err = json.Unmarshal(w.Body.Bytes(), &items)
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.Equal(t, "api-test", items[0]["Label"])
	assert.Equal(t, "eu-west-1", items[0]["Region"])
	// Secret should NOT be in the API response (empty string, not the actual secret)
	secret, _ := items[0]["SecretAccessKey"].(string)
	assert.Empty(t, secret)
}

func TestQueueDetailPeekDoesNotReceiveAndDeletesByID(t *testing.T) {
	manager := newTestManager()
	log := logger.New("ui-test", logger.UncontextualLoggerType)
	srv := openUI(ui.NewServer(0, manager, newTestCredStore(), log, false, nil))
	q, err := manager.CreateQueue("peek-queue", nil)
	require.NoError(t, err)
	require.NoError(t, q.Store().SendMessage(context.Background(), &types.Message{MessageID: "m-1", Body: "hello"}, 0))

	for i := 0; i < 3; i++ {
		w := httptest.NewRecorder()
		srv.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/queues/peek-queue", nil))
		require.Equal(t, http.StatusOK, w.Code)
		assert.Contains(t, w.Body.String(), "hello")
		assert.Contains(t, w.Body.String(), `action="/queues/peek-queue/messages/m-1/delete"`)
	}
	assert.Equal(t, 1, q.ApproximateNumberOfMessages(), "viewing the queue leaves the message visible")
	assert.Equal(t, 0, q.ApproximateNumberOfMessagesNotVisible())

	req := httptest.NewRequest(http.MethodPost, "/queues/peek-queue/messages/m-1/delete", nil)
	req.Header.Set("Origin", "http://example.com")
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)
	assert.Equal(t, http.StatusSeeOther, w.Code)
	assert.Contains(t, w.Header().Get("Location"), "success=")
	assert.Equal(t, 0, q.ApproximateNumberOfMessages())
}

// openUI serves the UI without sign-in (auth.enabled: false) so tests can
// exercise the pages directly; sign-in is covered in pkgs/v1/server/ui.
func openUI[T interface {
	SetAuth(sharedui.Auth) *sharedui.Server
}](s T) T {
	s.SetAuth(sharedui.Auth{Open: true})
	return s
}

// TestTerraformPage checks that the Terraform tab points the provider at this
// server and shows examples/sqs/terraform/main.tf.
func TestTerraformPage(t *testing.T) {
	rec := httptest.NewRecorder()
	newTestServer().Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/terraform", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	assert.Contains(t, body, `href="/terraform" class="nav-link active"`)
	assert.Contains(t, body, `data-copy="terraform-provider"`)
	assert.Contains(t, body, `sqs = &#34;http://localhost:9324&#34;`)
	assert.Contains(t, body, `aws_sqs_queue_redrive_policy`)
}
