package flags

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"strings"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/common/id"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
	"github.com/tguidoux/openaws/pkgs/v1/flags/eval"
	"github.com/tguidoux/openaws/pkgs/v1/flags/schema"
)

// tokenTTL is how long a configuration token stays valid (AppConfig: 24h).
const tokenTTL = 24 * time.Hour

// sessionToken is the signed state carried by AppConfigData configuration
// tokens: OpenFlags keeps no per-session state on the server.
type sessionToken struct {
	ApplicationId string `json:"a"`
	EnvironmentId string `json:"e"`
	ProfileId     string `json:"p"`
	ClientId      string `json:"c"`
	// Version is the version last returned to the client (0 = none yet).
	Version      int   `json:"v"`
	PollInterval int   `json:"i"`
	Expires      int64 `json:"x"`
	// NotBefore enforces the poll interval loosely (AppConfig rejects early
	// polls with BadRequestException).
	NotBefore int64 `json:"n,omitempty"`
}

func (e *Engine) signToken(t sessionToken) string {
	payload, _ := json.Marshal(t)
	enc := base64.RawURLEncoding.EncodeToString(payload)
	mac := hmac.New(sha256.New, e.opts.Secret)
	mac.Write([]byte(enc))
	return enc + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (e *Engine) parseToken(token string) (*sessionToken, error) {
	enc, sig, ok := strings.Cut(token, ".")
	if !ok {
		return nil, badRequest("Invalid configuration token")
	}
	mac := hmac.New(sha256.New, e.opts.Secret)
	mac.Write([]byte(enc))
	want := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(sig), []byte(want)) {
		return nil, badRequest("Invalid configuration token")
	}
	payload, err := base64.RawURLEncoding.DecodeString(enc)
	if err != nil {
		return nil, badRequest("Invalid configuration token")
	}
	var t sessionToken
	if err := json.Unmarshal(payload, &t); err != nil {
		return nil, badRequest("Invalid configuration token")
	}
	if e.now().Unix() > t.Expires {
		return nil, &Error{Code: CodeBadRequest, Message: "Configuration token has expired", Reason: "InvalidParameters"}
	}
	return &t, nil
}

// StartConfigurationSession starts an AppConfigData session. Identifiers
// may be IDs or names.
func (e *Engine) StartConfigurationSession(app, env, profile string, minPollInterval int) (string, error) {
	if minPollInterval != 0 && (minPollInterval < 15 || minPollInterval > 86400) {
		return "", badRequest("RequiredMinimumPollIntervalInSeconds must be between 15 and 86400")
	}
	t, err := e.ResolveTarget(app, env, profile)
	if err != nil {
		return "", err
	}
	interval := e.opts.PollIntervalSeconds
	if minPollInterval > interval {
		interval = minPollInterval
	}
	return e.signToken(sessionToken{
		ApplicationId: t.Application.Id, EnvironmentId: t.Environment.Id, ProfileId: t.Profile.Id,
		ClientId: id.NewUUID(), PollInterval: interval, Expires: e.now().Add(tokenTTL).Unix(),
	}), nil
}

// LatestConfiguration is the result of GetLatestConfiguration.
type LatestConfiguration struct {
	NextPollConfigurationToken string
	NextPollIntervalInSeconds  int
	ContentType                string
	VersionLabel               string
	// Configuration is empty when the client already has the latest version.
	Configuration []byte
}

// GetLatestConfiguration returns the configuration deployed for the
// session's client, or an empty body when it has not changed since the
// previous call.
func (e *Engine) GetLatestConfiguration(token string) (*LatestConfiguration, error) {
	t, err := e.parseToken(token)
	if err != nil {
		return nil, err
	}
	out := &LatestConfiguration{NextPollIntervalInSeconds: t.PollInterval}
	err = e.store.View(func(r kv.Reader) error {
		var env Environment
		if err := getEnv(r, t.ApplicationId, t.EnvironmentId, &env); err != nil {
			return err
		}
		var profile ConfigurationProfile
		if err := getProfile(r, t.ApplicationId, t.ProfileId, &profile); err != nil {
			return err
		}
		var st DeployedState
		if err := e.deployedState(r, t.ApplicationId, t.EnvironmentId, t.ProfileId, &st); err != nil {
			return err
		}
		version := versionForClient(&st, t.ClientId)
		if version == 0 || version == t.Version {
			return nil
		}
		v, err := getVersionNumber(r, t.ApplicationId, t.ProfileId, version)
		if err != nil {
			return err
		}
		out.ContentType = v.ContentType
		out.VersionLabel = v.VersionLabel
		out.Configuration, err = servedContent(&profile, &env, v)
		t.Version = version
		return err
	})
	if err != nil {
		return nil, err
	}
	t.Expires = e.now().Add(tokenTTL).Unix()
	out.NextPollConfigurationToken = e.signToken(*t)
	return out, nil
}

// servedContent is what AppConfig clients receive for a version: the raw
// content for freeform profiles, the context-free flag values for feature
// flag profiles (like AppConfig, which strips the flag definitions).
func servedContent(p *ConfigurationProfile, env *Environment, v *HostedConfigurationVersion) ([]byte, error) {
	if p.Type != schema.ProfileTypeFeatureFlags {
		return v.Content, nil
	}
	doc, err := schema.Parse(v.Content)
	if err != nil {
		return nil, invalidConfiguration(err)
	}
	return json.Marshal(doc.StaticValues(schema.Environment{ID: env.Id, Name: env.Name}))
}

// ServedConfiguration is the result of the legacy GetConfiguration action.
type ServedConfiguration struct {
	Content              []byte
	ContentType          string
	ConfigurationVersion string
}

// GetConfiguration implements the deprecated AppConfig GetConfiguration
// action: the content is omitted when clientVersion is already current.
func (e *Engine) GetConfiguration(app, env, profile, clientID, clientVersion string) (*ServedConfiguration, error) {
	if clientID == "" {
		return nil, badRequest("ClientId is required")
	}
	t, err := e.ResolveTarget(app, env, profile)
	if err != nil {
		return nil, err
	}
	out := &ServedConfiguration{}
	err = e.store.View(func(r kv.Reader) error {
		var st DeployedState
		if err := e.deployedState(r, t.Application.Id, t.Environment.Id, t.Profile.Id, &st); err != nil {
			return err
		}
		version := versionForClient(&st, clientID)
		if version == 0 {
			return notFound("Configuration", "No configuration has been deployed to environment %s", t.Environment.Name)
		}
		out.ConfigurationVersion = itoa(version)
		if out.ConfigurationVersion == clientVersion {
			return nil
		}
		v, err := getVersionNumber(r, t.Application.Id, t.Profile.Id, version)
		if err != nil {
			return err
		}
		out.ContentType = v.ContentType
		out.Content, err = servedContent(t.Profile, t.Environment, v)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// rolloutBucket hashes a client into [0, 1) for gradual deployments.
func rolloutBucket(seed, clientID string) float64 {
	n, _ := eval.Hash(seed, clientID, 2)
	return n
}

// ConfigurationTokenTarget returns the application, environment and profile
// IDs of a valid configuration token (used to authorize
// GetLatestConfiguration).
func (e *Engine) ConfigurationTokenTarget(token string) (appID, envID, profileID string, err error) {
	t, err := e.parseToken(token)
	if err != nil {
		return "", "", "", err
	}
	return t.ApplicationId, t.EnvironmentId, t.ProfileId, nil
}
