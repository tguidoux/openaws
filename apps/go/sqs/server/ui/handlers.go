// Package ui serves the OpenSQS web dashboard: server-rendered queue
// management pages plus the shared openaws credentials and metrics pages,
// built on pkgs/v1/server/ui.
package ui

import (
	"crypto/md5"
	"embed"
	"encoding/hex"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/id"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	sharedui "github.com/tguidoux/openaws/pkgs/v1/server/ui"
	"github.com/tguidoux/openaws/pkgs/v1/sqs/queue"
	"github.com/tguidoux/openaws/pkgs/v1/sqs/queue/types"
)

//go:embed templates/*.html
var templatesFS embed.FS

// pages lists every SQS page template; each is parsed together with the
// shared layout. The credentials and metrics pages use the shared templates.
var pages = map[string]string{
	"index.html":        mustRead("templates/index.html"),
	"error.html":        mustRead("templates/error.html"),
	"queue.html":        mustRead("templates/queue.html"),
	"create_queue.html": mustRead("templates/create_queue.html"),
	"credentials.html":  sharedui.CredentialsTemplate(),
	"metrics.html":      sharedui.MetricsTemplate(),
	"terraform.html":    sharedui.TerraformTemplate(),
}

var templates = sharedui.ParsePages(pages, nil)

// mustRead reads one of this package's embedded page templates.
func mustRead(name string) string {
	b, err := templatesFS.ReadFile(name)
	if err != nil {
		panic(fmt.Sprintf("failed to read template %s: %v", name, err))
	}
	return string(b)
}

// handler holds dependencies for UI HTTP handlers.
type handler struct {
	manager        *queue.QueueManager
	credStore      credentials.CredentialStore
	log            logger.LoggerInterface
	metricsEnabled bool
	creds          *sharedui.CredentialHandler
}

func newHandler(manager *queue.QueueManager, credStore credentials.CredentialStore, log logger.LoggerInterface, metricsEnabled bool) *handler {
	h := &handler{manager: manager, credStore: credStore, log: log, metricsEnabled: metricsEnabled}
	h.creds = sharedui.NewCredentialHandler(
		credStore, log,
		buildEndpointURL(manager.NodeAddress()),
		manager.Region(), manager.AccountID(),
		func(w http.ResponseWriter, cp *sharedui.CredentialsPage) {
			h.decorateSharedPage(cp.Page)
			h.renderTemplate(w, "credentials.html", cp)
		},
	)
	return h
}

// decorateSharedPage fills the service identity on a page built by the
// shared credentials/metrics handlers.
func (h *handler) decorateSharedPage(p *sharedui.Page) {
	p.Base = sqsBase
	p.MetricsEnabled = h.metricsEnabled
}

// pageData is the base data passed to SQS queue templates. It carries the
// shared layout fields plus the queue list.
type pageData struct {
	sharedui.Page
	Queues []queueListItem
	// List is the sort and page state of the queue table's headers and pager.
	List sharedui.ListState
	// ErrorPage is the data of the error page (error.html).
	ErrorPage sharedui.ErrorPage
}

// queueDetailData is the data for the queue detail page.
type queueDetailData struct {
	sharedui.Page
	Name           string
	IsFifo         bool
	URL            string
	ARN            string
	Attrs          []attrPair
	Tags           map[string]string
	Available      int
	InFlight       int
	Delayed        int
	Messages       []messageDisplay
	EndpointURL    string
	Region         string
	AccountID      string
	CLISendCommand string
	CLIRecvCommand string
}

// --- Data models for templates ---

type queueListItem struct {
	Name      string
	IsFifo    bool
	Available int
	InFlight  int
	Delayed   int
	URL       string
}

// attrPair is one queue attribute row: a plain label, the AWS attribute name
// (shown as a hint so users can map it to the API) and the value with its unit.
type attrPair struct {
	Label   string
	APIName string
	Value   string
}

type messageDisplay struct {
	MessageID     string
	ReceiptHandle string
	Body          string
	ReceiveCount  int
	SentTimestamp string
}

// newQueueListItem builds a queueListItem from a queue and manager context.
func newQueueListItem(q *queue.Queue, mgr *queue.QueueManager) queueListItem {
	counts := q.MessageCounts()
	return queueListItem{
		Name:      q.Name(),
		IsFifo:    q.IsFifo(),
		Available: counts.Available,
		InFlight:  counts.InFlight,
		Delayed:   counts.Delayed,
		URL:       q.URL(mgr.NodeAddress(), mgr.AccountID()),
	}
}

// newMessageDisplay builds a messageDisplay from a message.
func newMessageDisplay(m *types.Message) messageDisplay {
	return messageDisplay{
		MessageID:     m.MessageID,
		ReceiptHandle: m.ReceiptHandle,
		Body:          m.Body,
		ReceiveCount:  m.ApproximateReceiveCount,
		SentTimestamp: sharedui.FormatTime(m.SentTimestamp),
	}
}

// buildEndpointURL converts a node address like "localhost:9324" into a
// full URL with the http scheme (https when the address contains a scheme).
func buildEndpointURL(nodeAddress string) string {
	if strings.HasPrefix(nodeAddress, "http://") || strings.HasPrefix(nodeAddress, "https://") {
		return nodeAddress
	}
	return "http://" + nodeAddress
}

// buildCLIEnvVars produces shell export commands for the AWS CLI endpoint,
// region, and account ID. Used on every page that shows the AWS CLI card.
func buildCLIEnvVars(endpointURL, region, accountID string) string {
	return fmt.Sprintf("export AWS_ENDPOINT_URL=\"%s\"\nexport AWS_DEFAULT_REGION=\"%s\"\nexport AWS_ACCOUNT_ID=\"%s\"",
		endpointURL, region, accountID)
}

// sqsBase is the service identity and navigation of every page.
var sqsBase = sharedui.Base{
	ServiceName: "OpenSQS",
	// Queue counts change constantly: auto-refresh every 5s by default.
	DefaultRefresh: 5,
	NavLinks:       []sharedui.NavLink{{Key: "queues", Href: "/", Text: "Queues"}},
}

// newPage returns a page with the service identity, flash messages and CLI
// env vars filled from the request.
func (h *handler) newPage(r *http.Request, title string) sharedui.Page {
	return sharedui.Page{
		Base:           sqsBase,
		Title:          title,
		Nav:            "queues",
		Error:          r.URL.Query().Get("error"),
		Success:        r.URL.Query().Get("success"),
		MetricsEnabled: h.metricsEnabled,
		CLIEnvVars: buildCLIEnvVars(
			buildEndpointURL(h.manager.NodeAddress()), h.manager.Region(), h.manager.AccountID()),
	}
}

// --- HTML page handlers ---

// handleIndex renders the queue list page.
func (h *handler) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}

	queues := h.queueItems()
	list := sharedui.NewList(r, "name", []string{"name", "type", "available", "inflight", "delayed"}, len(queues)).
		Columns("name", "Name", "type", "Type", "available", "Available", "inflight", "In-flight", "delayed", "Delayed")
	sharedui.SortBy(queues, list.Sort, func(q queueListItem) sharedui.SortKey {
		switch list.Sort.Key {
		case "type":
			return sharedui.SortKey{Text: fmt.Sprint(q.IsFifo), Tie: q.Name}
		case "available":
			return sharedui.SortKey{Number: float64(q.Available), Tie: q.Name}
		case "inflight":
			return sharedui.SortKey{Number: float64(q.InFlight), Tie: q.Name}
		case "delayed":
			return sharedui.SortKey{Number: float64(q.Delayed), Tie: q.Name}
		}
		return sharedui.SortKey{Text: q.Name}
	})
	data := pageData{
		Page:   h.newPage(r, "Queues"),
		Queues: sharedui.PageSlice(queues, list.List),
		List:   list,
	}
	h.renderTemplate(w, "index.html", data)
}

// handleCreateQueueForm renders the create queue form.
func (h *handler) handleCreateQueueForm(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	page := h.newPage(r, "Create Queue")
	page.HideRefreshControl = true // a form, no data to refresh
	h.renderTemplate(w, "create_queue.html", pageData{Page: page})
}

// handleCreateQueue handles POST /queues/create. A validation error
// re-renders the form with the submitted values and the error under its field.
func (h *handler) handleCreateQueue(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Redirect(w, r, "/queues/new?error=Invalid+form+data", http.StatusSeeOther)
		return
	}

	queueName := strings.TrimSpace(r.FormValue("queueName"))
	invalid := func(field, msg string) {
		page := h.newPage(r, "Create Queue")
		page.Error = "The queue was not created. Fix the highlighted field."
		page.Form = map[string]string{}
		for k := range r.PostForm {
			page.Form[k] = r.PostForm.Get(k)
		}
		page.FieldErrors = map[string]string{field: msg}
		w.WriteHeader(http.StatusBadRequest)
		h.renderTemplate(w, "create_queue.html", pageData{Page: page})
	}
	if queueName == "" {
		invalid("queueName", "Enter a queue name.")
		return
	}

	// Validate queue name: alphanumeric, hyphens, underscores, and optional .fifo suffix
	if !isValidQueueName(queueName) {
		invalid("queueName", "Use only letters, numbers, hyphens and underscores (up to 80 characters).")
		return
	}

	attrs := queue.NewDefaultQueueAttributes()

	if r.FormValue("fifoQueue") == "on" {
		attrs.FifoQueue = true
		if !strings.HasSuffix(queueName, ".fifo") {
			invalid("queueName", "FIFO queue names must end with .fifo.")
			return
		}
	}

	if r.FormValue("contentBasedDeduplication") == "on" {
		attrs.ContentBasedDeduplication = true
	}

	if v := r.FormValue("visibilityTimeout"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			attrs.VisibilityTimeout = n
		}
	}
	if v := r.FormValue("delaySeconds"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			attrs.DelaySeconds = n
		}
	}
	if v := r.FormValue("receiveMessageWaitTimeSeconds"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			attrs.ReceiveMessageWaitTimeSeconds = n
		}
	}

	_, err := h.manager.CreateQueue(queueName, attrs)
	if err != nil {
		h.log.Errorf("failed to create queue %q: %v", queueName, err)
		invalid("queueName", sharedui.MessageOf(err))
		return
	}

	h.log.Infof("created queue %q", queueName)
	http.Redirect(w, r, "/queues/"+url.PathEscape(queueName)+"?success=Queue+created", http.StatusSeeOther)
}

// handleQueueRoutes dispatches queue-specific routes.
// Paths: /queues/{name}, /queues/{name}/delete, /queues/{name}/purge,
// /queues/{name}/messages, /queues/{name}/messages/{messageID}/delete
func (h *handler) handleQueueRoutes(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/queues/")
	parts := strings.Split(path, "/")

	if len(parts) == 0 || parts[0] == "" {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}

	// URL-decode the queue name (may contain encoded characters)
	queueName, err := url.PathUnescape(parts[0])
	if err != nil {
		http.Error(w, "Invalid queue name encoding", http.StatusBadRequest)
		return
	}

	// POST /queues/{name}/delete
	if len(parts) == 2 && parts[1] == "delete" && r.Method == http.MethodPost {
		h.handleDeleteQueue(w, r, queueName)
		return
	}

	// POST /queues/{name}/purge
	if len(parts) == 2 && parts[1] == "purge" && r.Method == http.MethodPost {
		h.handlePurgeQueue(w, r, queueName)
		return
	}

	// POST /queues/{name}/messages
	if len(parts) == 2 && parts[1] == "messages" && r.Method == http.MethodPost {
		h.handleSendMessage(w, r, queueName)
		return
	}

	// POST /queues/{name}/messages/{messageID}/delete
	if len(parts) == 4 && parts[1] == "messages" && parts[3] == "delete" && r.Method == http.MethodPost {
		messageID, err := url.PathUnescape(parts[2])
		if err != nil {
			http.Error(w, "Invalid message ID encoding", http.StatusBadRequest)
			return
		}
		h.handleDeleteMessage(w, r, queueName, messageID)
		return
	}

	// GET /queues/{name}
	if len(parts) == 1 && r.Method == http.MethodGet {
		h.handleQueueDetail(w, r, queueName)
		return
	}

	http.NotFound(w, r)
}

// handleDeleteQueue deletes a queue.
func (h *handler) handleDeleteQueue(w http.ResponseWriter, r *http.Request, queueName string) {
	if err := h.manager.DeleteQueue(queueName); err != nil {
		h.log.Errorf("failed to delete queue %q: %v", queueName, err)
		http.Redirect(w, r, "/?error="+url.QueryEscape(sharedui.MessageOf(err)), http.StatusSeeOther)
		return
	}
	h.log.Infof("deleted queue %q", queueName)
	http.Redirect(w, r, "/?success=Queue+deleted", http.StatusSeeOther)
}

// handleBulkQueues deletes or purges the queues selected on the index page.
// Every selected queue is attempted; the ones that fail are reported and the
// others are handled.
func (h *handler) handleBulkQueues(w http.ResponseWriter, r *http.Request) {
	sel, err := sharedui.ParseBulk(r)
	if err != nil {
		http.Redirect(w, r, "/?error="+url.QueryEscape(sharedui.MessageOf(err)), http.StatusSeeOther)
		return
	}
	done, failed := 0, []string{}
	for _, name := range sel.IDs {
		var err error
		switch sel.Action {
		case "delete":
			err = h.manager.DeleteQueue(name)
		case "purge":
			var q *queue.Queue
			if q, err = h.manager.LookupQueue(name); err == nil {
				err = q.Store().Purge(r.Context())
			}
		default:
			err = fmt.Errorf("unknown action %q", sel.Action)
		}
		if err != nil {
			h.log.Errorf("bulk %s of queue %q failed: %v", sel.Action, name, err)
			failed = append(failed, name+": "+sharedui.MessageOf(err))
			continue
		}
		h.log.Infof("bulk %s of queue %q", sel.Action, name)
		done++
	}
	verb := "deleted"
	if sel.Action == "purge" {
		verb = "purged"
	}
	msg := fmt.Sprintf("%d queues %s", done, verb)
	if done == 1 {
		msg = fmt.Sprintf("1 queue %s", verb)
	}
	key := "success"
	if len(failed) > 0 {
		msg = fmt.Sprintf("%s. %d not %s: %s", msg, len(failed), verb, strings.Join(failed, "; "))
		key = "error"
	}
	http.Redirect(w, r, "/?"+key+"="+url.QueryEscape(msg), http.StatusSeeOther)
}

// handlePurgeQueue removes all messages from a queue.
func (h *handler) handlePurgeQueue(w http.ResponseWriter, r *http.Request, queueName string) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	q, err := h.manager.LookupQueue(queueName)
	if err != nil {
		http.Redirect(w, r, "/?error=Queue+not+found", http.StatusSeeOther)
		return
	}
	if err := q.Store().Purge(r.Context()); err != nil {
		h.log.Errorf("failed to purge queue %q: %v", queueName, err)
		http.Redirect(w, r, "/queues/"+url.PathEscape(queueName)+"?error=Failed+to+purge", http.StatusSeeOther)
		return
	}
	h.log.Infof("purged queue %q", queueName)
	http.Redirect(w, r, "/queues/"+url.PathEscape(queueName)+"?success=Queue+purged", http.StatusSeeOther)
}

// handleSendMessage sends a message typed into the queue detail form.
func (h *handler) handleSendMessage(w http.ResponseWriter, r *http.Request, queueName string) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Redirect(w, r, "/queues/"+url.PathEscape(queueName)+"?error=Invalid+form+data", http.StatusSeeOther)
		return
	}

	q, err := h.manager.LookupQueue(queueName)
	if err != nil {
		http.Redirect(w, r, "/?error=Queue+not+found", http.StatusSeeOther)
		return
	}

	body := r.FormValue("body")
	if body == "" {
		http.Redirect(w, r, "/queues/"+url.PathEscape(queueName)+"?error=Message+body+is+required", http.StatusSeeOther)
		return
	}

	msg := &types.Message{
		MessageID: id.NewUUID(),
		Body:      body,
		MD5OfBody: computeMD5(body),
	}

	// FIFO-specific fields
	if q.IsFifo() {
		msg.MessageGroupID = r.FormValue("messageGroupId")
		msg.MessageDeduplicationID = r.FormValue("messageDeduplicationId")
	}

	delaySeconds := 0
	if d := r.FormValue("delaySeconds"); d != "" {
		v, err := strconv.Atoi(d)
		if err != nil || v < 0 || v > types.MaxDelaySeconds {
			http.Redirect(w, r, "/queues/"+url.PathEscape(queueName)+"?error=Invalid+delay+seconds", http.StatusSeeOther)
			return
		}
		delaySeconds = v
	}

	if err := q.Store().SendMessage(r.Context(), msg, delaySeconds); err != nil {
		h.log.Errorf("failed to send message to queue %q: %v", queueName, err)
		http.Redirect(w, r, "/queues/"+url.PathEscape(queueName)+"?error=Failed+to+send+message", http.StatusSeeOther)
		return
	}

	h.log.Infof("sent message to queue %q", queueName)
	http.Redirect(w, r, "/queues/"+url.PathEscape(queueName)+"?success=Message+sent", http.StatusSeeOther)
}

// handleDeleteMessage deletes a peeked message by its message ID.
func (h *handler) handleDeleteMessage(w http.ResponseWriter, r *http.Request, queueName, messageID string) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	q, err := h.manager.LookupQueue(queueName)
	if err != nil {
		http.Redirect(w, r, "/?error=Queue+not+found", http.StatusSeeOther)
		return
	}

	if err := q.Store().DeleteMessageByID(r.Context(), messageID); err != nil {
		h.log.Errorf("failed to delete message from queue %q: %v", queueName, err)
		http.Redirect(w, r, "/queues/"+url.PathEscape(queueName)+"?error=Failed+to+delete+message", http.StatusSeeOther)
		return
	}

	h.log.Infof("deleted message from queue %q", queueName)
	http.Redirect(w, r, "/queues/"+url.PathEscape(queueName)+"?success=Message+deleted", http.StatusSeeOther)
}

// handleQueueDetail renders the queue detail page.
func (h *handler) handleQueueDetail(w http.ResponseWriter, r *http.Request, queueName string) {
	q, err := h.manager.LookupQueue(queueName)
	if err != nil {
		w.WriteHeader(http.StatusNotFound)
		p := h.newPage(r, "Not found")
		h.renderTemplate(w, "error.html", pageData{Page: p, ErrorPage: sharedui.ErrorPage{
			Message: fmt.Sprintf("Queue %q does not exist.", queueName), NotFound: true, BackHref: "/", BackText: "Queues",
		}})
		return
	}

	attrs := q.Attributes()
	arn := q.ARN(h.manager.Region(), h.manager.AccountID())

	attrPairs := buildAttrPairs(attrs)

	// Peek messages for display without receiving them (no receive count,
	// visibility or redrive change).
	msgs, err := q.Store().PeekMessages(r.Context(), 10)
	if err != nil {
		h.log.Errorf("failed to peek messages for queue %q: %v", queueName, err)
	}
	msgDisplays := make([]messageDisplay, 0, len(msgs))
	for _, m := range msgs {
		msgDisplays = append(msgDisplays, newMessageDisplay(m))
	}

	counts := q.MessageCounts()
	data := queueDetailData{
		Page:        h.newPage(r, "Queue: "+q.Name()),
		Name:        q.Name(),
		IsFifo:      q.IsFifo(),
		URL:         q.URL(h.manager.NodeAddress(), h.manager.AccountID()),
		ARN:         arn,
		Attrs:       attrPairs,
		Tags:        q.Tags(),
		Available:   counts.Available,
		InFlight:    counts.InFlight,
		Delayed:     counts.Delayed,
		Messages:    msgDisplays,
		EndpointURL: buildEndpointURL(h.manager.NodeAddress()),
		Region:      h.manager.Region(),
		AccountID:   h.manager.AccountID(),
	}
	data.CLISendCommand = fmt.Sprintf("aws sqs send-message --queue-url \"%s\" --message-body \"hello\"", data.URL)
	data.CLIRecvCommand = fmt.Sprintf("aws sqs receive-message --queue-url \"%s\"", data.URL)

	h.renderTemplate(w, "queue.html", data)
}

// --- Credential routes (SQS route shapes over the shared handlers) ---

// handleCreateCredential handles POST /credentials/create.
func (h *handler) handleCreateCredential(w http.ResponseWriter, r *http.Request) {
	h.creds.Create(w, r)
}

// handleCredentialRoutes dispatches credential-specific routes.
// Paths: /credentials/{id}/delete
func (h *handler) handleCredentialRoutes(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/credentials/")
	parts := strings.Split(path, "/")

	if len(parts) == 0 || parts[0] == "" {
		http.Redirect(w, r, "/credentials", http.StatusSeeOther)
		return
	}

	credID := parts[0]

	// POST /credentials/{id}/delete
	if len(parts) == 2 && parts[1] == "delete" && r.Method == http.MethodPost {
		r.SetPathValue("id", credID)
		h.creds.Delete(w, r)
		return
	}

	http.NotFound(w, r)
}

// --- JSON API handlers ---

// handleAPIQueues returns queue list as JSON for auto-refresh.
func (h *handler) handleAPIQueues(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, h.queueItems())
}

// queueItems lists the queues sorted by name, so rows keep their place
// between page loads and refreshes.
func (h *handler) queueItems() []queueListItem {
	queues := h.manager.ListQueues("")
	items := make([]queueListItem, 0, len(queues))
	for _, q := range queues {
		items = append(items, newQueueListItem(q, h.manager))
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Name < items[j].Name })
	return items
}

// handleAPIQueueMessages returns messages for a queue as JSON.
func (h *handler) handleAPIQueueMessages(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/api/queues/")
	parts := strings.Split(path, "/")

	if len(parts) == 0 || parts[0] == "" {
		writeJSONError(w, "queue name required", http.StatusBadRequest)
		return
	}

	queueName, err := url.PathUnescape(parts[0])
	if err != nil {
		writeJSONError(w, "invalid queue name encoding", http.StatusBadRequest)
		return
	}
	q, err := h.manager.LookupQueue(queueName)
	if err != nil {
		writeJSONError(w, "queue not found", http.StatusNotFound)
		return
	}

	// If sub-path is "messages", return message list
	if len(parts) == 2 && parts[1] == "messages" {
		msgs, err := q.Store().PeekMessages(r.Context(), 10)
		if err != nil {
			h.log.Errorf("failed to peek messages for queue %q: %v", queueName, err)
		}
		displays := make([]messageDisplay, 0, len(msgs))
		for _, m := range msgs {
			displays = append(displays, newMessageDisplay(m))
		}
		writeJSON(w, displays)
		return
	}

	// Otherwise return queue summary
	writeJSON(w, newQueueListItem(q, h.manager))
}

// --- Helpers ---

// renderTemplate executes the named template with the given data.
func (h *handler) renderTemplate(w http.ResponseWriter, name string, data any) {
	t, ok := templates[name]
	if !ok {
		http.Error(w, "Template not found", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := t.ExecuteTemplate(w, "layout", data); err != nil {
		// Template execution failed. If headers haven't been written yet,
		// send a proper error response; otherwise just log — we can't
		// recover the response once writing has started.
		h.log.Errorf("template execution failed for %s: %v", name, err)
	}
}

func writeJSON(w http.ResponseWriter, data any) {
	w.Header().Set("Content-Type", "application/json")
	sharedui.WriteJSON(w, data)
}

func writeJSONError(w http.ResponseWriter, msg string, code int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	sharedui.WriteJSON(w, map[string]string{"error": msg})
}

// buildAttrPairs converts QueueAttributes into a sorted list of name-value pairs for display.
func buildAttrPairs(attrs *queue.QueueAttributes) []attrPair {
	all := attrs.AllAttributes()
	return []attrPair{
		{"Visibility timeout", types.AttributeVisibilityTimeout, withSeconds(all[types.AttributeVisibilityTimeout])},
		{"Maximum message size", types.AttributeMaximumMessageSize, withBytes(all[types.AttributeMaximumMessageSize])},
		{"Message retention", types.AttributeMessageRetentionPeriod, withSeconds(all[types.AttributeMessageRetentionPeriod])},
		{"Delivery delay", types.AttributeDelaySeconds, withSeconds(all[types.AttributeDelaySeconds])},
		{"Receive wait time", types.AttributeReceiveMessageWaitTimeSeconds, withSeconds(all[types.AttributeReceiveMessageWaitTimeSeconds])},
		{"FIFO queue", types.AttributeFifoQueue, yesNo(all[types.AttributeFifoQueue])},
		{"Content-based deduplication", types.AttributeContentBasedDeduplication, yesNo(all[types.AttributeContentBasedDeduplication])},
		{"Queue ARN", types.AttributeQueueArn, all[types.AttributeQueueArn]},
		{"Dead-letter queue policy", types.AttributeRedrivePolicy, orDash(all[types.AttributeRedrivePolicy])},
		{"Managed encryption (SSE-SQS)", types.AttributeSqsManagedSseEnabled, yesNo(all[types.AttributeSqsManagedSseEnabled])},
	}
}

// withSeconds renders a number of seconds with its unit and, for long
// durations, the equivalent in minutes, hours or days.
func withSeconds(v string) string {
	n, err := strconv.Atoi(v)
	if err != nil {
		return orDash(v)
	}
	out := plural(n, "second")
	switch {
	case n >= 86400 && n%86400 == 0:
		out += " (" + plural(n/86400, "day") + ")"
	case n >= 3600 && n%3600 == 0:
		out += " (" + plural(n/3600, "hour") + ")"
	case n >= 60 && n%60 == 0:
		out += " (" + plural(n/60, "minute") + ")"
	}
	return out
}

func plural(n int, unit string) string {
	if n == 1 {
		return "1 " + unit
	}
	return fmt.Sprintf("%d %ss", n, unit)
}

// withBytes renders a byte count with its unit and the KiB equivalent.
func withBytes(v string) string {
	n, err := strconv.Atoi(v)
	if err != nil {
		return orDash(v)
	}
	if n >= 1024 && n%1024 == 0 {
		return fmt.Sprintf("%d bytes (%d KiB)", n, n/1024)
	}
	return fmt.Sprintf("%d bytes", n)
}

func yesNo(v string) string {
	switch v {
	case "true":
		return "Yes"
	case "false":
		return "No"
	}
	return orDash(v)
}

func orDash(v string) string {
	if v == "" {
		return "—"
	}
	return v
}

// isValidQueueName checks if a queue name contains only allowed characters.
// Allowed: alphanumeric, hyphens, underscores, and optional .fifo suffix.
func isValidQueueName(name string) bool {
	for _, c := range name {
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.') {
			return false
		}
	}
	return true
}

var _ = template.Must // keep html/template imported for ParsePages type parity
var _ = prometheus.DefaultGatherer

// computeMD5 returns the hex-encoded MD5 hash of the input string.
func computeMD5(s string) string {
	h := md5.Sum([]byte(s))
	return hex.EncodeToString(h[:])
}
