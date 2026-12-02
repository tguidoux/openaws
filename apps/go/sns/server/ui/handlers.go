package ui

import (
	"encoding/json"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/sns"
	"github.com/tguidoux/openaws/pkgs/v1/sns/delivery"
)

// ---------------------------------------------------------------------------
// Topics
// ---------------------------------------------------------------------------

type topicRow struct {
	Topic         *sns.Topic
	Subscriptions string
	FIFO          bool
}

func (h *handler) topicsPage(w http.ResponseWriter, r *http.Request) {
	var rows []topicRow
	tok := ""
	for {
		topics, next, err := h.engine.ListTopics(sns.Page{NextToken: tok})
		if err != nil {
			h.fail(w, r, err)
			return
		}
		for _, t := range topics {
			attrs, _ := h.engine.TopicAttributes(t.ARN)
			rows = append(rows, topicRow{Topic: t, Subscriptions: attrs["SubscriptionsConfirmed"] + " / " + attrs["SubscriptionsPending"], FIFO: t.FIFO()})
		}
		if next == "" {
			break
		}
		tok = next
	}
	h.render(w, "topics.html", page(r, "Topics", "topics"), map[string]any{
		"Topics": rows, "Endpoint": h.endpoint, "CLI": h.cliEnv(),
	})
}

func (h *handler) createTopic(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.FormValue("name"))
	attrs := map[string]string{}
	if dn := r.FormValue("displayName"); dn != "" {
		attrs["DisplayName"] = dn
	}
	if r.FormValue("fifo") == "on" {
		attrs["FifoTopic"] = "true"
		if !strings.HasSuffix(name, ".fifo") {
			name += ".fifo"
		}
		if r.FormValue("contentDedup") == "on" {
			attrs["ContentBasedDeduplication"] = "true"
		}
	}
	t, err := h.engine.CreateTopic(name, attrs, nil)
	if err != nil {
		redirect(w, r, "/", "", err)
		return
	}
	redirect(w, r, "/topics/"+url.PathEscape(t.Name), "Topic created", nil)
}

func (h *handler) topicPage(w http.ResponseWriter, r *http.Request) {
	arn := h.engine.TopicARN(r.PathValue("name"))
	attrs, err := h.engine.TopicAttributes(arn)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	topic, _ := h.engine.GetTopic(arn)
	var subs []*sns.Subscription
	tok := ""
	for {
		page, next, err := h.engine.ListSubscriptionsByTopic(arn, sns.Page{NextToken: tok})
		if err != nil {
			h.fail(w, r, err)
			return
		}
		subs = append(subs, page...)
		if next == "" {
			break
		}
		tok = next
	}
	deliveries, _ := h.engine.DeliveryLog(sns.LogFilter{TopicARN: arn, Limit: 20})
	keys := make([]string, 0, len(attrs))
	for k := range attrs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	tagKeys := make([]string, 0, len(topic.Tags))
	for k := range topic.Tags {
		tagKeys = append(tagKeys, k)
	}
	sort.Strings(tagKeys)
	h.render(w, "topic.html", page(r, topic.Name, "topics"), map[string]any{
		"Topic": topic, "Attributes": attrs, "AttributeKeys": keys, "Subscriptions": subs, "Deliveries": deliveries,
		"TagKeys": tagKeys, "FIFO": topic.FIFO(),
		"Protocols": []string{"sqs", "https", "http", "email", "email-json", "sms", "application"},
	})
}

func (h *handler) deleteTopic(w http.ResponseWriter, r *http.Request) {
	if err := h.engine.DeleteTopic(h.engine.TopicARN(r.PathValue("name"))); err != nil {
		redirect(w, r, "/topics/"+url.PathEscape(r.PathValue("name")), "", err)
		return
	}
	redirect(w, r, "/", "Topic deleted", nil)
}

func (h *handler) setTopicAttribute(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	err := h.engine.SetTopicAttribute(h.engine.TopicARN(name), r.FormValue("attribute"), r.FormValue("value"))
	redirect(w, r, "/topics/"+url.PathEscape(name), "Attribute updated", err)
}

func (h *handler) subscribe(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	attrs := map[string]string{}
	if r.FormValue("raw") == "on" {
		attrs["RawMessageDelivery"] = "true"
	}
	if fp := strings.TrimSpace(r.FormValue("filterPolicy")); fp != "" {
		attrs["FilterPolicy"] = fp
		if r.FormValue("filterScope") == "MessageBody" {
			attrs["FilterPolicyScope"] = "MessageBody"
		}
	}
	res, err := h.engine.Subscribe(h.engine.TopicARN(name), r.FormValue("protocol"), strings.TrimSpace(r.FormValue("endpoint")), attrs)
	msg := "Subscription created"
	if err == nil && res.Subscription.Pending {
		msg = "Subscription created: a confirmation message was sent to the endpoint"
	}
	redirect(w, r, "/topics/"+url.PathEscape(name), msg, err)
}

func (h *handler) publishTopic(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	in := &sns.PublishInput{TopicARN: h.engine.TopicARN(name), Message: r.FormValue("message"), Subject: r.FormValue("subject"),
		GroupID: r.FormValue("groupId"), DeduplicationID: r.FormValue("dedupId")}
	if r.FormValue("json") == "on" {
		in.MessageStructure = "json"
	}
	attrs, err := parseAttributes(r.FormValue("attributes"))
	if err != nil {
		redirect(w, r, "/topics/"+url.PathEscape(name), "", err)
		return
	}
	in.Attributes = attrs
	out, err := h.engine.Publish(in)
	if err != nil {
		redirect(w, r, "/topics/"+url.PathEscape(name), "", err)
		return
	}
	redirect(w, r, "/topics/"+url.PathEscape(name), "Published message "+out.MessageID, nil)
}

// parseAttributes reads "name=value" lines (String attributes; prefix the
// value with "number:" for Number attributes).
func parseAttributes(text string) (map[string]sns.MessageAttribute, error) {
	out := map[string]sns.MessageAttribute{}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			return nil, &sns.Error{Code: "InvalidParameter", Message: "message attributes must be name=value lines", Status: http.StatusBadRequest}
		}
		a := sns.MessageAttribute{DataType: "String", StringValue: strings.TrimSpace(v)}
		if n, ok := strings.CutPrefix(a.StringValue, "number:"); ok {
			a = sns.MessageAttribute{DataType: "Number", StringValue: n}
		}
		out[strings.TrimSpace(k)] = a
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// Subscriptions
// ---------------------------------------------------------------------------

func (h *handler) subscriptionsPage(w http.ResponseWriter, r *http.Request) {
	var subs []*sns.Subscription
	tok := ""
	for {
		page, next, err := h.engine.ListSubscriptions(sns.Page{NextToken: tok})
		if err != nil {
			h.fail(w, r, err)
			return
		}
		subs = append(subs, page...)
		if next == "" {
			break
		}
		tok = next
	}
	h.render(w, "subscriptions.html", page(r, "Subscriptions", "subscriptions"), map[string]any{"Subscriptions": subs})
}

func (h *handler) subscriptionPage(w http.ResponseWriter, r *http.Request) {
	arn := r.URL.Query().Get("arn")
	s, err := h.engine.GetSubscription(arn)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	attrs, _ := h.engine.SubscriptionAttributes(arn)
	h.render(w, "subscription.html", page(r, "Subscription", "subscriptions"), map[string]any{
		"Sub": s, "Attributes": attrs, "TopicName": strings.TrimPrefix(s.TopicARN, h.engine.TopicARN("")),
	})
}

func subscriptionURL(arn string) string { return "/subscriptions/view?arn=" + url.QueryEscape(arn) }

func (h *handler) unsubscribe(w http.ResponseWriter, r *http.Request) {
	arn := r.FormValue("arn")
	back := r.FormValue("back")
	if back == "" || !strings.HasPrefix(back, "/") || strings.HasPrefix(back, "//") {
		back = "/subscriptions"
	}
	redirect(w, r, back, "Subscription deleted", h.engine.Unsubscribe(arn))
}

func (h *handler) setSubscriptionAttribute(w http.ResponseWriter, r *http.Request) {
	arn := r.FormValue("arn")
	err := h.engine.SetSubscriptionAttribute(arn, r.FormValue("attribute"), strings.TrimSpace(r.FormValue("value")))
	redirect(w, r, subscriptionURL(arn), "Attribute updated", err)
}

func (h *handler) resendConfirmation(w http.ResponseWriter, r *http.Request) {
	arn := r.FormValue("arn")
	redirect(w, r, subscriptionURL(arn), "Confirmation message sent", h.engine.ResendConfirmation(arn))
}

// ---------------------------------------------------------------------------
// Mobile push
// ---------------------------------------------------------------------------

type appRow struct {
	App       *sns.PlatformApplication
	Endpoints int
}

func (h *handler) mobilePage(w http.ResponseWriter, r *http.Request) {
	h.renderMobile(w, r, "", "")
}

func (h *handler) renderMobile(w http.ResponseWriter, r *http.Request, vapidPrivate, vapidPublic string) {
	apps, _, err := h.engine.ListPlatformApplications(sns.Page{})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	var rows []appRow
	for _, a := range apps {
		eps, _, _ := h.engine.ListEndpointsByPlatformApplication(a.ARN, sns.Page{})
		rows = append(rows, appRow{App: a, Endpoints: len(eps)})
	}
	h.render(w, "mobile.html", page(r, "Mobile push", "mobile"), map[string]any{
		"Apps": rows, "VapidPrivate": vapidPrivate, "VapidPublic": vapidPublic,
	})
}

func (h *handler) createApp(w http.ResponseWriter, r *http.Request) {
	platform := r.FormValue("platform")
	attrs := map[string]string{}
	set := func(attr, field string) {
		if v := strings.TrimSpace(r.FormValue(field)); v != "" {
			attrs[attr] = v
		}
	}
	set("PlatformCredential", "credential")
	set("PlatformPrincipal", "principal")
	set("ApplePlatformTeamID", "teamId")
	set("ApplePlatformBundleID", "bundleId")
	set("VapidSubject", "vapidSubject")
	if err := validateCredentials(platform, attrs); err != nil {
		redirect(w, r, "/mobile", "", err)
		return
	}
	app, err := h.engine.CreatePlatformApplication(strings.TrimSpace(r.FormValue("name")), platform, attrs)
	if err != nil {
		redirect(w, r, "/mobile", "", err)
		return
	}
	redirect(w, r, appURL(app), "Platform application created", nil)
}

// validateCredentials checks provider credentials before storing them, so
// configuration mistakes show up in the form rather than at delivery time.
func validateCredentials(platform string, attrs map[string]string) error {
	bad := func(err error) error {
		return &sns.Error{Code: "InvalidParameter", Message: err.Error(), Status: http.StatusBadRequest}
	}
	switch platform {
	case sns.PlatformGCM:
		if err := delivery.ValidateFCMCredential(attrs["PlatformCredential"]); err != nil {
			return bad(err)
		}
	case sns.PlatformAPNS, sns.PlatformAPNSSandbox:
		if err := delivery.ValidateAPNSCredential(attrs["PlatformCredential"]); err != nil {
			return bad(err)
		}
	case sns.PlatformWebPush:
		if err := delivery.ValidateVAPIDKeys(attrs["PlatformCredential"], attrs["PlatformPrincipal"]); err != nil {
			return bad(err)
		}
	}
	return nil
}

func (h *handler) generateVAPID(w http.ResponseWriter, r *http.Request) {
	priv, pub, err := delivery.GenerateVAPIDKeys()
	if err != nil {
		redirect(w, r, "/mobile", "", err)
		return
	}
	h.renderMobile(w, r, priv, pub)
}

func appURL(a *sns.PlatformApplication) string {
	return "/mobile/apps/" + url.PathEscape(a.Platform) + "/" + url.PathEscape(a.Name)
}

func (h *handler) appARN(r *http.Request) string {
	return h.engine.TopicARN("app/" + r.PathValue("platform") + "/" + r.PathValue("name"))
}

func (h *handler) appPage(w http.ResponseWriter, r *http.Request) {
	app, err := h.engine.GetPlatformApplication(h.appARN(r))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	var eps []*sns.Endpoint
	tok := ""
	for {
		page, next, err := h.engine.ListEndpointsByPlatformApplication(app.ARN, sns.Page{NextToken: tok})
		if err != nil {
			h.fail(w, r, err)
			return
		}
		eps = append(eps, page...)
		if next == "" {
			break
		}
		tok = next
	}
	keys := make([]string, 0, len(app.Attributes))
	for k := range app.Attributes {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	h.render(w, "app.html", page(r, app.Name, "mobile"), map[string]any{"App": app, "Endpoints": eps, "AttributeKeys": keys})
}

func (h *handler) deleteApp(w http.ResponseWriter, r *http.Request) {
	redirect(w, r, "/mobile", "Platform application deleted", h.engine.DeletePlatformApplication(h.appARN(r)))
}

func (h *handler) setAppAttributes(w http.ResponseWriter, r *http.Request) {
	arn := h.appARN(r)
	back := "/mobile/apps/" + url.PathEscape(r.PathValue("platform")) + "/" + url.PathEscape(r.PathValue("name"))
	attrs := map[string]string{}
	if v := r.FormValue("enabled"); v != "" {
		attrs["Enabled"] = v
	}
	if v := strings.TrimSpace(r.FormValue("credential")); v != "" {
		attrs["PlatformCredential"] = v
	}
	if v := strings.TrimSpace(r.FormValue("principal")); v != "" {
		attrs["PlatformPrincipal"] = v
	}
	if _, ok := attrs["PlatformCredential"]; ok {
		check := map[string]string{"PlatformCredential": attrs["PlatformCredential"], "PlatformPrincipal": attrs["PlatformPrincipal"]}
		if r.PathValue("platform") != sns.PlatformWebPush || check["PlatformPrincipal"] != "" {
			if err := validateCredentials(r.PathValue("platform"), check); err != nil {
				redirect(w, r, back, "", err)
				return
			}
		}
	}
	redirect(w, r, back, "Application updated", h.engine.SetPlatformApplicationAttributes(arn, attrs))
}

func (h *handler) createEndpoint(w http.ResponseWriter, r *http.Request) {
	arn := h.appARN(r)
	back := "/mobile/apps/" + url.PathEscape(r.PathValue("platform")) + "/" + url.PathEscape(r.PathValue("name"))
	attrs := map[string]string{}
	if u := strings.TrimSpace(r.FormValue("userId")); u != "" {
		attrs["UserId"] = u
	}
	_, err := h.engine.CreatePlatformEndpoint(arn, strings.TrimSpace(r.FormValue("token")), r.FormValue("customUserData"), attrs)
	redirect(w, r, back, "Endpoint created", err)
}

func (h *handler) deleteEndpoint(w http.ResponseWriter, r *http.Request) {
	arn := r.FormValue("arn")
	back := "/mobile"
	if ep, err := h.engine.GetEndpoint(arn); err == nil {
		if app, err := h.engine.GetPlatformApplication(ep.ApplicationARN); err == nil {
			back = appURL(app)
		}
	}
	redirect(w, r, back, "Endpoint deleted", h.engine.DeleteEndpoint(arn))
}

func (h *handler) toggleEndpoint(w http.ResponseWriter, r *http.Request) {
	arn := r.FormValue("arn")
	ep, err := h.engine.GetEndpoint(arn)
	if err != nil {
		redirect(w, r, "/mobile", "", err)
		return
	}
	app, _ := h.engine.GetPlatformApplication(ep.ApplicationARN)
	enabled := "true"
	if ep.Enabled {
		enabled = "false"
	}
	redirect(w, r, appURL(app), "Endpoint updated", h.engine.SetEndpointAttributes(arn, map[string]string{"Enabled": enabled}))
}

func (h *handler) userPage(w http.ResponseWriter, r *http.Request) {
	user := strings.TrimSpace(r.URL.Query().Get("id"))
	data := map[string]any{"User": user}
	if user != "" {
		eps, err := h.engine.UserEndpoints(user)
		if err != nil {
			h.fail(w, r, err)
			return
		}
		data["Endpoints"] = eps
		data["Deliveries"], _ = h.engine.DeliveryLog(sns.LogFilter{UserID: user, Limit: 50})
	}
	h.render(w, "user.html", page(r, "User devices", "mobile"), data)
}

// ---------------------------------------------------------------------------
// App keys
// ---------------------------------------------------------------------------

func (h *handler) appKeysPage(w http.ResponseWriter, r *http.Request) {
	h.renderAppKeys(w, r, nil)
}

// renderAppKeys renders the app keys page; extra carries secrets shown once
// (rendered directly, never put in a redirect URL).
func (h *handler) renderAppKeys(w http.ResponseWriter, r *http.Request, extra map[string]any) {
	keys, err := h.engine.ListAppKeys()
	if err != nil {
		h.fail(w, r, err)
		return
	}
	apps, _, _ := h.engine.ListPlatformApplications(sns.Page{})
	data := map[string]any{"Keys": keys, "Apps": apps, "Endpoint": h.endpoint}
	for k, v := range extra {
		data[k] = v
	}
	p := page(r, "App keys", "appkeys")
	if extra != nil {
		p.Success, _ = extra["Success"].(string)
	}
	h.render(w, "appkeys.html", p, data)
}

func (h *handler) createAppKey(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		redirect(w, r, "/appkeys", "", err)
		return
	}
	var topics []string
	for _, t := range strings.FieldsFunc(r.FormValue("topics"), func(c rune) bool { return c == ',' || c == '\n' || c == ' ' }) {
		topics = append(topics, strings.TrimSpace(t))
	}
	key, err := h.engine.CreateAppKey(sns.AppKeyInput{
		ApplicationARNs: r.Form["apps"], Topics: topics, Description: r.FormValue("description"),
		AllowUnverifiedUserIDs: r.FormValue("unverified") == "on",
	})
	if err != nil {
		redirect(w, r, "/appkeys", "", err)
		return
	}
	h.renderAppKeys(w, r, map[string]any{
		"Created": key.Key, "UserSecret": key.UserSecret, "Success": "App key created: copy it now, it is not shown again",
	})
}

func (h *handler) deleteAppKey(w http.ResponseWriter, r *http.Request) {
	redirect(w, r, "/appkeys", "App key revoked", h.engine.DeleteAppKey(r.PathValue("id")))
}

func (h *handler) mintUserToken(w http.ResponseWriter, r *http.Request) {
	user := strings.TrimSpace(r.FormValue("userId"))
	if user == "" {
		redirect(w, r, "/appkeys", "", &sns.Error{Code: "InvalidParameter", Message: "User ID is required", Status: http.StatusBadRequest})
		return
	}
	tok, err := h.engine.AppKeyUserToken(r.PathValue("id"), user, 30*24*time.Hour)
	if err != nil {
		redirect(w, r, "/appkeys", "", err)
		return
	}
	h.renderAppKeys(w, r, map[string]any{"UserToken": tok, "TokenUser": user, "Success": "User token created (valid 30 days)"})
}

// ---------------------------------------------------------------------------
// Send test notification
// ---------------------------------------------------------------------------

func (h *handler) sendPage(w http.ResponseWriter, r *http.Request) {
	topics, _, _ := h.engine.ListTopics(sns.Page{})
	apps, _, _ := h.engine.ListPlatformApplications(sns.Page{})
	var endpoints []*sns.Endpoint
	for _, a := range apps {
		eps, _, _ := h.engine.ListEndpointsByPlatformApplication(a.ARN, sns.Page{})
		endpoints = append(endpoints, eps...)
	}
	q := r.URL.Query()
	h.render(w, "send.html", page(r, "Send test notification", "send"), map[string]any{
		"Topics": topics, "Endpoints": endpoints, "Target": q.Get("target"), "Mode": q.Get("mode"),
	})
}

func (h *handler) send(w http.ResponseWriter, r *http.Request) {
	in := &sns.PublishInput{Message: r.FormValue("message"), Subject: r.FormValue("subject")}
	target := strings.TrimSpace(r.FormValue("target"))
	mode := r.FormValue("mode")
	switch mode {
	case "topic":
		in.TopicARN = target
	case "endpoint":
		in.TargetARN = target
	case "user":
		in.TargetUserID = target
	case "phone":
		in.PhoneNumber = target
	}
	if r.FormValue("data") != "" {
		var data map[string]any
		if err := json.Unmarshal([]byte(r.FormValue("data")), &data); err != nil {
			redirect(w, r, "/send", "", &sns.Error{Code: "InvalidParameter", Message: "Data must be a JSON object", Status: http.StatusBadRequest})
			return
		}
		in.MessageStructure = "json"
		in.Message = pushStructure(in.Subject, in.Message, data)
	}
	back := "/send?" + url.Values{"mode": {mode}, "target": {target}}.Encode()
	out, err := h.engine.Publish(in)
	if err != nil {
		redirect(w, r, back, "", err)
		return
	}
	redirect(w, r, "/deliveries?messageId="+url.QueryEscape(out.MessageID), "Sent: "+itoa(out.Deliveries)+" deliveries queued", nil)
}

// pushStructure builds a MessageStructure=json message with a notification
// and a data payload for every push platform.
func pushStructure(title, body string, data map[string]any) string {
	strData := map[string]string{}
	for k, v := range data {
		if s, ok := v.(string); ok {
			strData[k] = s
		} else {
			b, _ := json.Marshal(v)
			strData[k] = string(b)
		}
	}
	gcm, _ := json.Marshal(map[string]any{"notification": map[string]string{"title": title, "body": body}, "data": strData})
	apsAlert := map[string]any{"alert": map[string]string{"title": title, "body": body}, "sound": "default"}
	apnsDoc := map[string]any{"aps": apsAlert}
	for k, v := range data {
		apnsDoc[k] = v
	}
	apns, _ := json.Marshal(apnsDoc)
	web, _ := json.Marshal(map[string]any{"title": title, "body": body, "data": data})
	msg, _ := json.Marshal(map[string]string{
		"default": body, "GCM": string(gcm), "APNS": string(apns), "APNS_SANDBOX": string(apns),
		"WEBPUSH": string(web), "FAKE": string(web),
	})
	return string(msg)
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// ---------------------------------------------------------------------------
// Delivery log, test inbox, SMS
// ---------------------------------------------------------------------------

func (h *handler) deliveriesPage(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f := sns.LogFilter{MessageID: q.Get("messageId"), TopicARN: q.Get("topicArn"), Endpoint: q.Get("endpointArn"), UserID: q.Get("userId"), Status: q.Get("status"), Limit: 200}
	recs, err := h.engine.DeliveryLog(f)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	p := page(r, "Delivery log", "deliveries")
	p.Refresh = 5
	h.render(w, "deliveries.html", p, map[string]any{
		"Records": recs, "Filter": f, "Pending": h.engine.PendingDeliveries(),
		"Statuses": []string{sns.StatusPending, sns.StatusRetrying, sns.StatusSuccess, sns.StatusFailed, sns.StatusDLQ},
	})
}

func (h *handler) inboxPage(w http.ResponseWriter, r *http.Request) {
	var msgs []delivery.Captured
	if h.fake != nil {
		msgs = h.fake.Messages()
	}
	p := page(r, "Test inbox", "inbox")
	p.Refresh = 5
	h.render(w, "inbox.html", p, map[string]any{"Messages": msgs, "Enabled": h.fake != nil})
}

func (h *handler) clearInbox(w http.ResponseWriter, r *http.Request) {
	if h.fake != nil {
		h.fake.Reset()
	}
	redirect(w, r, "/inbox", "Inbox cleared", nil)
}

func (h *handler) smsPage(w http.ResponseWriter, r *http.Request) {
	phones, _, err := h.engine.ListOptedOut(sns.Page{})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	attrs, _ := h.engine.SMSAttributes(nil)
	h.render(w, "sms.html", page(r, "SMS", "sms"), map[string]any{"OptedOut": phones, "Attributes": attrs})
}

func (h *handler) optOut(w http.ResponseWriter, r *http.Request) {
	redirect(w, r, "/sms", "Phone number opted out", h.engine.OptOut(strings.TrimSpace(r.FormValue("phone"))))
}

func (h *handler) optIn(w http.ResponseWriter, r *http.Request) {
	redirect(w, r, "/sms", "Phone number opted in", h.engine.OptIn(strings.TrimSpace(r.FormValue("phone"))))
}

func (h *handler) setSMSAttributes(w http.ResponseWriter, r *http.Request) {
	attrs := map[string]string{}
	for _, k := range []string{"DefaultSMSType", "DefaultSenderID", "MonthlySpendLimit"} {
		if v := strings.TrimSpace(r.FormValue(k)); v != "" {
			attrs[k] = v
		}
	}
	redirect(w, r, "/sms", "SMS settings saved", h.engine.SetSMSAttributes(attrs))
}
