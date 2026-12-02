package sns

import (
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
)

var appNameRe = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,256}$`)

// settableAppAttributes are the platform application attributes clients may set.
var settableAppAttributes = map[string]bool{
	"PlatformCredential": true, "PlatformPrincipal": true, "Enabled": true,
	"EventEndpointCreated": true, "EventEndpointDeleted": true, "EventEndpointUpdated": true, "EventDeliveryFailure": true,
	"SuccessFeedbackRoleArn": true, "FailureFeedbackRoleArn": true, "SuccessFeedbackSampleRate": true,
	"ApplePlatformTeamID": true, "ApplePlatformBundleID": true, "AuthenticationMethod": true,
	// OpenSNS extensions: VAPID subject for Web Push.
	"VapidSubject": true,
}

func appKey(platform, name string) string { return platform + "/" + name }

// CreatePlatformApplication creates a platform application. Credentials
// are encrypted at rest and never returned by GetPlatformApplicationAttributes.
func (e *Engine) CreatePlatformApplication(name, platform string, attrs map[string]string) (*PlatformApplication, error) {
	if !appNameRe.MatchString(name) {
		return nil, errInvalidParameter("Name")
	}
	if !slices.Contains(Platforms, platform) {
		return nil, errInvalidParameter("Platform Reason: %s is not supported (supported: %s)", platform, strings.Join(Platforms, ", "))
	}
	if err := validateAppAttributes(platform, attrs, true); err != nil {
		return nil, err
	}
	app := &PlatformApplication{
		Name: name, ARN: e.arnPrefix() + "app/" + platform + "/" + name, Platform: platform,
		Attributes: map[string]string{"Enabled": "true"}, CreatedAt: e.now(),
	}
	if err := e.applyAppAttributes(app, attrs); err != nil {
		return nil, err
	}
	err := e.store.Update(func(tx kv.Tx) error {
		if _, err := tx.Get(bucketApps, appKey(platform, name)); err == nil {
			return errInvalidParameter("Name Reason: An application with the same name already exists")
		} else if !isNotFound(err) {
			return err
		}
		return kv.PutJSON(tx, bucketApps, appKey(platform, name), app)
	})
	return app, err
}

func validateAppAttributes(platform string, attrs map[string]string, create bool) error {
	for k, v := range attrs {
		if !settableAppAttributes[k] {
			return errInvalidParameter("Attributes Reason: Unknown attribute %s", k)
		}
		if k == "Enabled" && v != "true" && v != "false" {
			return errInvalidParameter("Attributes Reason: Enabled must be true or false")
		}
	}
	if !create {
		return nil
	}
	switch platform {
	case PlatformGCM:
		if attrs["PlatformCredential"] == "" {
			return errInvalidParameter("Attributes Reason: PlatformCredential (FCM service account JSON) is required")
		}
	case PlatformAPNS, PlatformAPNSSandbox:
		if attrs["PlatformCredential"] == "" || attrs["PlatformPrincipal"] == "" {
			return errInvalidParameter("Attributes Reason: PlatformCredential and PlatformPrincipal are required")
		}
		if attrs["AuthenticationMethod"] != "Certificate" && (attrs["ApplePlatformTeamID"] == "" || attrs["ApplePlatformBundleID"] == "") {
			return errInvalidParameter("Attributes Reason: ApplePlatformTeamID and ApplePlatformBundleID are required for token authentication")
		}
	case PlatformWebPush:
		if attrs["PlatformCredential"] == "" || attrs["PlatformPrincipal"] == "" {
			return errInvalidParameter("Attributes Reason: PlatformCredential (VAPID private key) and PlatformPrincipal (VAPID public key) are required")
		}
	}
	return nil
}

func (e *Engine) applyAppAttributes(app *PlatformApplication, attrs map[string]string) error {
	for k, v := range attrs {
		switch k {
		case "PlatformCredential":
			enc, err := e.encrypt(v)
			if err != nil {
				return err
			}
			app.Credential = enc
		case "PlatformPrincipal":
			enc, err := e.encrypt(v)
			if err != nil {
				return err
			}
			app.Principal = enc
			if app.Platform == PlatformWebPush {
				// The VAPID public key is public: clients need it to subscribe.
				app.Attributes["VapidPublicKey"] = v
			}
		default:
			app.Attributes[k] = v
		}
	}
	if (app.Platform == PlatformAPNS || app.Platform == PlatformAPNSSandbox) && app.Attributes["AuthenticationMethod"] == "" {
		app.Attributes["AuthenticationMethod"] = "Token"
	}
	return nil
}

// GetPlatformApplication returns an application by ARN.
func (e *Engine) GetPlatformApplication(arn string) (*PlatformApplication, error) {
	p := e.ParseARN(arn)
	if p.Kind != ARNApplication {
		return nil, errInvalidParameter("PlatformApplicationArn")
	}
	var app PlatformApplication
	err := e.store.View(func(r kv.Reader) error { return kv.GetJSON(r, bucketApps, appKey(p.Platform, p.App), &app) })
	if isNotFound(err) {
		return nil, errNotFound("PlatformApplication does not exist")
	}
	return &app, err
}

// PlatformApplicationAttributes returns the public attributes of an application.
func (e *Engine) PlatformApplicationAttributes(arn string) (map[string]string, error) {
	app, err := e.GetPlatformApplication(arn)
	if err != nil {
		return nil, err
	}
	return copyMap(app.Attributes), nil
}

// SetPlatformApplicationAttributes updates application attributes.
func (e *Engine) SetPlatformApplicationAttributes(arn string, attrs map[string]string) error {
	p := e.ParseARN(arn)
	if p.Kind != ARNApplication {
		return errInvalidParameter("PlatformApplicationArn")
	}
	if err := validateAppAttributes(p.Platform, attrs, false); err != nil {
		return err
	}
	return e.store.Update(func(tx kv.Tx) error {
		var app PlatformApplication
		if err := kv.GetJSON(tx, bucketApps, appKey(p.Platform, p.App), &app); err != nil {
			if isNotFound(err) {
				return errNotFound("PlatformApplication does not exist")
			}
			return err
		}
		if err := e.applyAppAttributes(&app, attrs); err != nil {
			return err
		}
		return kv.PutJSON(tx, bucketApps, appKey(p.Platform, p.App), &app)
	})
}

// DeletePlatformApplication deletes an application and its endpoints.
func (e *Engine) DeletePlatformApplication(arn string) error {
	p := e.ParseARN(arn)
	if p.Kind != ARNApplication {
		return errInvalidParameter("PlatformApplicationArn")
	}
	prefix := appKey(p.Platform, p.App) + "/"
	return e.store.Update(func(tx kv.Tx) error {
		endpoints, err := kv.ListJSON[*Endpoint](tx, bucketEndpoints, prefix)
		if err != nil {
			return err
		}
		for _, ep := range endpoints {
			if err := e.deleteEndpointTx(tx, p.Platform, p.App, ep); err != nil {
				return err
			}
		}
		return tx.Delete(bucketApps, appKey(p.Platform, p.App))
	})
}

// ListPlatformApplications lists applications sorted by ARN.
func (e *Engine) ListPlatformApplications(page Page) ([]*PlatformApplication, string, error) {
	var apps []*PlatformApplication
	err := e.store.View(func(r kv.Reader) error {
		var err error
		apps, err = kv.ListJSON[*PlatformApplication](r, bucketApps, "")
		return err
	})
	if err != nil {
		return nil, "", err
	}
	sort.Slice(apps, func(i, j int) bool { return apps[i].ARN < apps[j].ARN })
	out, next := paginate(apps, func(a *PlatformApplication) string { return a.ARN }, page)
	return out, next, nil
}

// appCredentials returns the decrypted credential and principal.
func (e *Engine) appCredentials(app *PlatformApplication) (string, string, error) {
	cred, err := e.decrypt(app.Credential)
	if err != nil {
		return "", "", err
	}
	principal, err := e.decrypt(app.Principal)
	return cred, principal, err
}

// ---------------------------------------------------------------------------
// Endpoints
// ---------------------------------------------------------------------------

func endpointKey(platform, app, id string) string { return platform + "/" + app + "/" + id }

func userEndpointKey(userID, arn string) string { return userID + "\x00" + arn }

// CreatePlatformEndpoint registers a device token. Like AWS it is
// idempotent: the same token returns the existing endpoint (and fails if
// the attributes differ). attrs may hold CustomUserData, Enabled and the
// UserId extension.
func (e *Engine) CreatePlatformEndpoint(appARN, token, customUserData string, attrs map[string]string) (*Endpoint, error) {
	return e.createEndpoint(appARN, token, customUserData, attrs, false)
}

// RegisterDevice creates or updates the endpoint of a device token: unlike
// CreatePlatformEndpoint it updates the attributes of an existing endpoint
// and re-enables it (device self-registration, OpenSNS extension).
func (e *Engine) RegisterDevice(appARN, token, customUserData string, attrs map[string]string) (*Endpoint, error) {
	return e.createEndpoint(appARN, token, customUserData, attrs, true)
}

func (e *Engine) createEndpoint(appARN, token, customUserData string, attrs map[string]string, upsert bool) (*Endpoint, error) {
	app, err := e.GetPlatformApplication(appARN)
	if err != nil {
		return nil, err
	}
	if token == "" || len(token) > 4096 {
		return nil, errInvalidParameter("Token")
	}
	if len(customUserData) > 2048 {
		return nil, errInvalidParameter("CustomUserData")
	}
	for k, v := range attrs {
		switch k {
		case "CustomUserData", "Token":
		case "Enabled":
			if v != "true" && v != "false" {
				return nil, errInvalidParameter("Attributes Reason: Enabled must be true or false")
			}
		case "UserId":
			if len(v) > 256 {
				return nil, errInvalidParameter("Attributes Reason: UserId must be at most 256 characters")
			}
		default:
			return nil, errInvalidParameter("Attributes Reason: Unknown attribute %s", k)
		}
	}
	if attrs["CustomUserData"] != "" && customUserData == "" {
		customUserData = attrs["CustomUserData"]
	}
	tokenKey := endpointKey(app.Platform, app.Name, sha256Hex(token))
	var out *Endpoint
	err = e.store.Update(func(tx kv.Tx) error {
		if idb, err := tx.Get(bucketEndpointTokens, tokenKey); err == nil {
			var ep Endpoint
			if err := kv.GetJSON(tx, bucketEndpoints, endpointKey(app.Platform, app.Name, string(idb)), &ep); err == nil {
				if !upsert {
					if (customUserData != "" && customUserData != ep.CustomUserData) ||
						(attrs["UserId"] != "" && attrs["UserId"] != ep.UserID) ||
						(attrs["Enabled"] != "" && attrs["Enabled"] != boolString(ep.Enabled)) {
						return errInvalidParameter("Token Reason: Endpoint %s already exists with the same Token, but different attributes.", ep.ARN)
					}
					out = &ep
					return nil
				}
				if customUserData != "" {
					ep.CustomUserData = customUserData
				}
				if uid, ok := attrs["UserId"]; ok && uid != ep.UserID {
					if err := e.moveUserIndex(tx, &ep, uid); err != nil {
						return err
					}
				}
				ep.Enabled = attrs["Enabled"] != "false"
				ep.DisabledReason = ""
				ep.UpdatedAt = e.now()
				out = &ep
				return kv.PutJSON(tx, bucketEndpoints, endpointKey(app.Platform, app.Name, ep.ID), &ep)
			} else if !isNotFound(err) {
				return err
			}
		} else if !isNotFound(err) {
			return err
		}
		id := newUUID()
		ep := &Endpoint{
			ID: id, ARN: e.arnPrefix() + "endpoint/" + app.Platform + "/" + app.Name + "/" + id, ApplicationARN: app.ARN,
			Token: token, CustomUserData: customUserData, Enabled: attrs["Enabled"] != "false",
			CreatedAt: e.now(), UpdatedAt: e.now(),
		}
		if uid := attrs["UserId"]; uid != "" {
			if err := e.moveUserIndex(tx, ep, uid); err != nil {
				return err
			}
		}
		out = ep
		if err := tx.Put(bucketEndpointTokens, tokenKey, []byte(id)); err != nil {
			return err
		}
		return kv.PutJSON(tx, bucketEndpoints, endpointKey(app.Platform, app.Name, id), ep)
	})
	return out, err
}

func (e *Engine) moveUserIndex(tx kv.Tx, ep *Endpoint, userID string) error {
	if ep.UserID != "" {
		if err := tx.Delete(bucketUserEndpoints, userEndpointKey(ep.UserID, ep.ARN)); err != nil {
			return err
		}
	}
	ep.UserID = userID
	if userID == "" {
		return nil
	}
	return tx.Put(bucketUserEndpoints, userEndpointKey(userID, ep.ARN), []byte(ep.ARN))
}

// GetEndpoint returns an endpoint by ARN.
func (e *Engine) GetEndpoint(arn string) (*Endpoint, error) {
	p := e.ParseARN(arn)
	if p.Kind != ARNEndpoint {
		return nil, errInvalidParameter("EndpointArn")
	}
	var ep Endpoint
	err := e.store.View(func(r kv.Reader) error {
		return kv.GetJSON(r, bucketEndpoints, endpointKey(p.Platform, p.App, p.Endpoint), &ep)
	})
	if isNotFound(err) {
		return nil, errNotFound("Endpoint does not exist")
	}
	return &ep, err
}

// SetEndpointAttributes updates Token, CustomUserData, Enabled and UserId.
func (e *Engine) SetEndpointAttributes(arn string, attrs map[string]string) error {
	p := e.ParseARN(arn)
	if p.Kind != ARNEndpoint {
		return errInvalidParameter("EndpointArn")
	}
	for k, v := range attrs {
		switch k {
		case "Token":
			if v == "" {
				return errInvalidParameter("Attributes Reason: Token must not be empty")
			}
		case "CustomUserData", "UserId":
		case "Enabled":
			if v != "true" && v != "false" {
				return errInvalidParameter("Attributes Reason: Enabled must be true or false")
			}
		default:
			return errInvalidParameter("Attributes Reason: Unknown attribute %s", k)
		}
	}
	return e.store.Update(func(tx kv.Tx) error {
		key := endpointKey(p.Platform, p.App, p.Endpoint)
		var ep Endpoint
		if err := kv.GetJSON(tx, bucketEndpoints, key, &ep); err != nil {
			if isNotFound(err) {
				return errNotFound("Endpoint does not exist")
			}
			return err
		}
		if tok, ok := attrs["Token"]; ok && tok != ep.Token {
			newKey := endpointKey(p.Platform, p.App, sha256Hex(tok))
			if _, err := tx.Get(bucketEndpointTokens, newKey); err == nil {
				return errInvalidParameter("Token Reason: another endpoint already uses this token")
			}
			if err := tx.Delete(bucketEndpointTokens, endpointKey(p.Platform, p.App, sha256Hex(ep.Token))); err != nil {
				return err
			}
			if err := tx.Put(bucketEndpointTokens, newKey, []byte(ep.ID)); err != nil {
				return err
			}
			ep.Token = tok
		}
		if v, ok := attrs["CustomUserData"]; ok {
			ep.CustomUserData = v
		}
		if v, ok := attrs["Enabled"]; ok {
			ep.Enabled = v == "true"
			if ep.Enabled {
				ep.DisabledReason = ""
			}
		}
		if v, ok := attrs["UserId"]; ok && v != ep.UserID {
			if err := e.moveUserIndex(tx, &ep, v); err != nil {
				return err
			}
		}
		ep.UpdatedAt = e.now()
		return kv.PutJSON(tx, bucketEndpoints, key, &ep)
	})
}

// DeleteEndpoint deletes an endpoint (missing endpoints succeed).
func (e *Engine) DeleteEndpoint(arn string) error {
	p := e.ParseARN(arn)
	if p.Kind != ARNEndpoint {
		return errInvalidParameter("EndpointArn")
	}
	return e.store.Update(func(tx kv.Tx) error {
		var ep Endpoint
		if err := kv.GetJSON(tx, bucketEndpoints, endpointKey(p.Platform, p.App, p.Endpoint), &ep); err != nil {
			if isNotFound(err) {
				return nil
			}
			return err
		}
		return e.deleteEndpointTx(tx, p.Platform, p.App, &ep)
	})
}

func (e *Engine) deleteEndpointTx(tx kv.Tx, platform, app string, ep *Endpoint) error {
	if ep.UserID != "" {
		if err := tx.Delete(bucketUserEndpoints, userEndpointKey(ep.UserID, ep.ARN)); err != nil {
			return err
		}
	}
	if err := tx.Delete(bucketEndpointTokens, endpointKey(platform, app, sha256Hex(ep.Token))); err != nil {
		return err
	}
	return tx.Delete(bucketEndpoints, endpointKey(platform, app, ep.ID))
}

// ListEndpointsByPlatformApplication lists the endpoints of an application.
func (e *Engine) ListEndpointsByPlatformApplication(appARN string, page Page) ([]*Endpoint, string, error) {
	app, err := e.GetPlatformApplication(appARN)
	if err != nil {
		return nil, "", err
	}
	var eps []*Endpoint
	err = e.store.View(func(r kv.Reader) error {
		var err error
		eps, err = kv.ListJSON[*Endpoint](r, bucketEndpoints, appKey(app.Platform, app.Name)+"/")
		return err
	})
	if err != nil {
		return nil, "", err
	}
	sort.Slice(eps, func(i, j int) bool { return eps[i].ARN < eps[j].ARN })
	out, next := paginate(eps, func(ep *Endpoint) string { return ep.ARN }, page)
	return out, next, nil
}

// UserEndpoints returns every endpoint registered for a user (extension).
func (e *Engine) UserEndpoints(userID string) ([]*Endpoint, error) {
	if userID == "" {
		return nil, errInvalidParameter("UserId")
	}
	var out []*Endpoint
	err := e.store.View(func(r kv.Reader) error {
		entries, err := r.List(bucketUserEndpoints, userID+"\x00")
		if err != nil {
			return err
		}
		for _, en := range entries {
			p := e.ParseARN(string(en.Value))
			var ep Endpoint
			if err := kv.GetJSON(r, bucketEndpoints, endpointKey(p.Platform, p.App, p.Endpoint), &ep); err != nil {
				if isNotFound(err) {
					continue
				}
				return err
			}
			out = append(out, &ep)
		}
		return nil
	})
	return out, err
}

// disableEndpoint disables an endpoint after a permanent delivery failure.
func (e *Engine) disableEndpoint(arn, reason string) {
	p := e.ParseARN(arn)
	err := e.store.Update(func(tx kv.Tx) error {
		key := endpointKey(p.Platform, p.App, p.Endpoint)
		var ep Endpoint
		if err := kv.GetJSON(tx, bucketEndpoints, key, &ep); err != nil {
			if isNotFound(err) {
				return nil
			}
			return err
		}
		ep.Enabled = false
		ep.DisabledReason = reason
		ep.UpdatedAt = e.now()
		return kv.PutJSON(tx, bucketEndpoints, key, &ep)
	})
	if err != nil {
		e.logf("sns: disabling endpoint %s: %v", arn, err)
	}
}
