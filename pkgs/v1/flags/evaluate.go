package flags

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"strings"

	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
	"github.com/tguidoux/openaws/pkgs/v1/flags/eval"
	"github.com/tguidoux/openaws/pkgs/v1/flags/schema"
)

// DeployedFlags is the feature-flag document deployed to an environment.
type DeployedFlags struct {
	Target   *Target
	Version  int
	Document *schema.Document
}

func (d *DeployedFlags) env() schema.Environment {
	return schema.Environment{ID: d.Target.Environment.Id, Name: d.Target.Environment.Name}
}

// GetDeployedFlags returns the flag document an environment serves to
// clientID (gradual deployments hash clients between versions; an empty
// clientID gets the stable version). With useLatest, the latest hosted
// version is used instead of the deployed one (preview / test panel).
func (e *Engine) GetDeployedFlags(app, env, profile, clientID string, useLatest bool) (*DeployedFlags, error) {
	t, err := e.ResolveTarget(app, env, profile)
	if err != nil {
		return nil, err
	}
	if t.Profile.Type != schema.ProfileTypeFeatureFlags {
		return nil, badRequest("Configuration profile %s is not a feature flag profile", t.Profile.Name)
	}
	out := &DeployedFlags{Target: t, Document: schema.New()}
	err = e.store.View(func(r kv.Reader) error {
		version := 0
		if useLatest {
			n, err := latestVersionNumber(r, t.Application.Id, t.Profile.Id)
			if err != nil {
				return err
			}
			version = n
		} else {
			var st DeployedState
			if err := e.deployedState(r, t.Application.Id, t.Environment.Id, t.Profile.Id, &st); err != nil {
				return err
			}
			if clientID == "" {
				version = st.StableVersion
				if version == 0 {
					version = st.TargetVersion
				}
			} else {
				version = versionForClient(&st, clientID)
			}
		}
		if version == 0 {
			return nil
		}
		v, err := getServedVersion(r, t.Application.Id, t.Profile.Id, version)
		if err != nil {
			return err
		}
		doc, err := schema.Parse(v.Content)
		if err != nil {
			return invalidConfiguration(err)
		}
		out.Version, out.Document = version, doc
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// EvaluationRequest is the input of Evaluate.
type EvaluationRequest struct {
	Application string
	Environment string
	Profile     string
	// Attributes describe the user (id, country, plan, appVersion, ...).
	Attributes eval.Attributes
	// Flags restricts the evaluation to these keys (empty = all).
	Flags []string
	// UseLatest evaluates the latest hosted version instead of the
	// deployed one.
	UseLatest bool
	// ForcedVariations pins experiments to variations (QA).
	ForcedVariations map[string]int
}

// EvaluatedFlag is the evaluation result of one flag.
type EvaluatedFlag struct {
	Key     string           `json:"key"`
	Enabled bool             `json:"enabled"`
	Value   schema.FlagValue `json:"value"`
	Source  eval.Source      `json:"source"`
	RuleID  string           `json:"ruleId,omitempty"`
	// Experiment is set when the user was bucketed into an experiment.
	Experiment *EvaluatedExperiment `json:"experiment,omitempty"`
}

// EvaluatedExperiment describes an experiment assignment.
type EvaluatedExperiment struct {
	Key          string `json:"key"`
	VariationKey string `json:"variationKey"`
	VariationID  int    `json:"variationId"`
	InExperiment bool   `json:"inExperiment"`
}

// EvaluationResult is the output of Evaluate.
type EvaluationResult struct {
	ApplicationId          string                   `json:"applicationId"`
	EnvironmentId          string                   `json:"environmentId"`
	ConfigurationProfileId string                   `json:"configurationProfileId"`
	ConfigurationVersion   int                      `json:"configurationVersion"`
	Flags                  map[string]EvaluatedFlag `json:"flags"`
}

// Evaluate evaluates flags for one user on the server side.
func (e *Engine) Evaluate(req EvaluationRequest) (*EvaluationResult, error) {
	clientID := ""
	if v, ok := req.Attributes["id"]; ok {
		clientID = hashKey(MarshalJSONValue(v))
	}
	d, err := e.GetDeployedFlags(req.Application, req.Environment, req.Profile, clientID, req.UseLatest)
	if err != nil {
		return nil, err
	}
	attrs := req.Attributes
	if attrs == nil {
		attrs = eval.Attributes{}
	}
	normalised, err := normaliseAttributes(attrs)
	if err != nil {
		return nil, badRequest("Invalid attributes: %v", err)
	}
	ctx := &eval.Context{Attributes: normalised, Features: d.Document.Compile(d.env()), ForcedVariations: req.ForcedVariations}
	keys := req.Flags
	if len(keys) == 0 {
		keys = d.Document.SortedFlagKeys()
	}
	out := &EvaluationResult{
		ApplicationId: d.Target.Application.Id, EnvironmentId: d.Target.Environment.Id,
		ConfigurationProfileId: d.Target.Profile.Id, ConfigurationVersion: d.Version,
		Flags: make(map[string]EvaluatedFlag, len(keys)),
	}
	for _, k := range keys {
		res := ctx.EvalFeature(k)
		value, _ := res.Value.(schema.FlagValue)
		if value == nil {
			value = schema.FlagValue{"enabled": false}
		}
		flag := EvaluatedFlag{Key: k, Enabled: value["enabled"] == true, Value: value, Source: res.Source, RuleID: res.RuleID}
		if res.ExperimentResult != nil {
			flag.Experiment = &EvaluatedExperiment{
				Key: res.Experiment.Key, VariationKey: res.ExperimentResult.Key,
				VariationID: res.ExperimentResult.VariationID, InExperiment: res.ExperimentResult.InExperiment,
			}
		}
		out.Flags[k] = flag
	}
	return out, nil
}

// normaliseAttributes round-trips attributes through JSON so numbers are
// float64 and nested values use map[string]any / []any, like the
// conditions they are compared with.
func normaliseAttributes(attrs eval.Attributes) (eval.Attributes, error) {
	data, err := json.Marshal(attrs)
	if err != nil {
		return nil, err
	}
	var out eval.Attributes
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// SDKPayload is the GrowthBook-compatible payload served to client SDKs.
type SDKPayload struct {
	Status      int                     `json:"status"`
	Features    map[string]eval.Feature `json:"features"`
	DateUpdated string                  `json:"dateUpdated,omitempty"`
	// Version is the OpenFlags configuration version of the payload.
	Version int `json:"version"`
	// Format is "growthbook" (truthy values) or "appconfig" (flag value
	// objects).
	Format string `json:"format"`
}

// BuildSDKPayload compiles the deployed document of a target into the SDK
// payload. growthBook selects the GrowthBook value convention.
func (e *Engine) BuildSDKPayload(app, env, profile string, growthBook bool) (*SDKPayload, error) {
	d, err := e.GetDeployedFlags(app, env, profile, "", false)
	if err != nil {
		return nil, err
	}
	p := &SDKPayload{Status: 200, Version: d.Version, Format: "appconfig"}
	if growthBook {
		p.Features = d.Document.CompileGrowthBook(d.env())
		p.Format = "growthbook"
	} else {
		p.Features = d.Document.Compile(d.env())
	}
	if st, err := e.GetDeployedState(d.Target.Application.Id, d.Target.Environment.Id, d.Target.Profile.Id); err == nil && st.Deployment != nil {
		t := st.Deployment.StartedAt
		if st.Deployment.CompletedAt != nil {
			t = st.Deployment.CompletedAt
		}
		p.DateUpdated = t.Format("2006-01-02T15:04:05.000Z")
	}
	return p, nil
}

// ---------------------------------------------------------------------------
// SDK keys
// ---------------------------------------------------------------------------

// sdkKeyPrefix marks OpenFlags SDK keys.
const sdkKeyPrefix = "sdk-"

func hashKey(k string) string {
	sum := sha256.Sum256([]byte(k))
	return hex.EncodeToString(sum[:])
}

// CreateSDKKey creates a client SDK key for a profile in an environment and
// returns the record and the plaintext key (shown once).
func (e *Engine) CreateSDKKey(ctx context.Context, appID, envID, profileID, description string) (*SDKKey, string, error) {
	raw := make([]byte, 24)
	if _, err := rand.Read(raw); err != nil {
		return nil, "", err
	}
	plain := sdkKeyPrefix + base64.RawURLEncoding.EncodeToString(raw)
	rec := &SDKKey{
		ID: newID() + newID(), Hash: hashKey(plain), Prefix: plain[:len(sdkKeyPrefix)+6],
		Description: description, ApplicationId: appID, EnvironmentId: envID,
		ConfigurationProfileId: profileID, CreatedAt: NewTime(e.now()), CreatedBy: ActorFrom(ctx),
	}
	err := e.store.Update(func(tx kv.Tx) error {
		var env Environment
		if err := getEnv(tx, appID, envID, &env); err != nil {
			return err
		}
		var p ConfigurationProfile
		if err := getProfile(tx, appID, profileID, &p); err != nil {
			return err
		}
		if p.Type != schema.ProfileTypeFeatureFlags {
			return badRequest("SDK keys can only be created for feature flag profiles")
		}
		if err := kv.PutJSON(tx, bucketSDKKeys, key(appID, rec.ID), rec); err != nil {
			return err
		}
		if err := tx.Put(bucketSDKKeyHash, rec.Hash, []byte(key(appID, rec.ID))); err != nil {
			return err
		}
		return e.recordAudit(ctx, tx, AuditEvent{Action: "CreateSDKKey", ResourceType: "SDKKey", ResourceID: rec.ID,
			ApplicationId: appID, Summary: auditf("created SDK key %s… for %q in %q", rec.Prefix, p.Name, env.Name)})
	})
	if err != nil {
		return nil, "", err
	}
	return rec, plain, nil
}

// ListSDKKeys lists an application's SDK keys.
func (e *Engine) ListSDKKeys(appID string) ([]SDKKey, error) {
	var out []SDKKey
	err := e.store.View(func(r kv.Reader) error {
		var err error
		out, err = kv.ListJSON[SDKKey](r, bucketSDKKeys, appID+"/")
		return err
	})
	return out, err
}

// DeleteSDKKey revokes an SDK key.
func (e *Engine) DeleteSDKKey(ctx context.Context, appID, keyID string) error {
	return e.store.Update(func(tx kv.Tx) error {
		var rec SDKKey
		if err := kv.GetJSON(tx, bucketSDKKeys, key(appID, keyID), &rec); err != nil {
			if err == kv.ErrNotFound {
				return notFound("SDKKey", "SDK key %s not found", keyID)
			}
			return err
		}
		if err := tx.Delete(bucketSDKKeys, key(appID, keyID)); err != nil {
			return err
		}
		if err := tx.Delete(bucketSDKKeyHash, rec.Hash); err != nil {
			return err
		}
		return e.recordAudit(ctx, tx, AuditEvent{Action: "DeleteSDKKey", ResourceType: "SDKKey", ResourceID: keyID,
			ApplicationId: appID, Summary: auditf("revoked SDK key %s…", rec.Prefix)})
	})
}

// LookupSDKKey resolves a plaintext SDK key. Keys are looked up by their
// SHA-256 hash and compared in constant time.
func (e *Engine) LookupSDKKey(plain string) (*SDKKey, error) {
	if !strings.HasPrefix(plain, sdkKeyPrefix) {
		return nil, notFound("SDKKey", "Unknown SDK key")
	}
	h := hashKey(plain)
	var rec SDKKey
	err := e.store.View(func(r kv.Reader) error {
		ref, err := r.Get(bucketSDKKeyHash, h)
		if err != nil {
			if err == kv.ErrNotFound {
				return notFound("SDKKey", "Unknown SDK key")
			}
			return err
		}
		return kv.GetJSON(r, bucketSDKKeys, string(ref), &rec)
	})
	if err != nil {
		return nil, err
	}
	if subtle.ConstantTimeCompare([]byte(rec.Hash), []byte(h)) != 1 {
		return nil, notFound("SDKKey", "Unknown SDK key")
	}
	return &rec, nil
}
