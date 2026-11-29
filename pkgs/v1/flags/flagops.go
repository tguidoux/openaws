package flags

import (
	"context"
	"encoding/json"
	"strconv"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
	"github.com/tguidoux/openaws/pkgs/v1/flags/schema"
)

func itoa(n int) string { return strconv.Itoa(n) }

// FlagDocument is the latest feature-flag document of a profile.
type FlagDocument struct {
	Profile *ConfigurationProfile
	// Version is the latest hosted version (nil when the profile is empty).
	Version  *HostedConfigurationVersion
	Document *schema.Document
}

// GetFlagDocument returns the latest feature-flag document of a profile
// (an empty document when it has no version yet).
func (e *Engine) GetFlagDocument(appID, profileID string) (*FlagDocument, error) {
	p, err := e.GetConfigurationProfile(appID, profileID)
	if err != nil {
		return nil, err
	}
	if p.Type != schema.ProfileTypeFeatureFlags {
		return nil, badRequest("Configuration profile %s is not a feature flag profile", p.Name)
	}
	v, err := e.LatestHostedConfigurationVersion(appID, profileID)
	if err != nil {
		return nil, err
	}
	out := &FlagDocument{Profile: p, Version: v, Document: schema.New()}
	if v != nil {
		doc, err := schema.Parse(v.Content)
		if err != nil {
			return nil, invalidConfiguration(err)
		}
		out.Document = doc
	}
	return out, nil
}

// EditFlags applies edit to the latest feature-flag document and stores the
// result as a new hosted version. The edit fails with ConflictException
// when another version was created concurrently.
func (e *Engine) EditFlags(ctx context.Context, appID, profileID, description string, edit func(doc *schema.Document) error) (*HostedConfigurationVersion, error) {
	current, err := e.GetFlagDocument(appID, profileID)
	if err != nil {
		return nil, err
	}
	if err := edit(current.Document); err != nil {
		return nil, err
	}
	if err := current.Document.Validate(); err != nil {
		return nil, invalidConfiguration(err)
	}
	content, err := current.Document.Marshal()
	if err != nil {
		return nil, err
	}
	latest := 0
	if current.Version != nil {
		latest = current.Version.VersionNumber
	}
	return e.CreateHostedConfigurationVersion(ctx, appID, profileID, CreateVersionInput{
		Content: content, ContentType: "application/json", Description: description,
		LatestVersionNumber: &latest,
	})
}

// PutFlag creates or replaces one flag (definition and default value).
func (e *Engine) PutFlag(ctx context.Context, appID, profileID, flagKey string, def schema.FlagDefinition, value schema.FlagValue) (*HostedConfigurationVersion, error) {
	return e.EditFlags(ctx, appID, profileID, "Update flag "+flagKey, func(doc *schema.Document) error {
		now := time.Now().UTC().Format(time.RFC3339)
		if old, ok := doc.Flags[flagKey]; ok {
			def.CreatedAt = old.CreatedAt
		} else {
			def.CreatedAt = now
		}
		def.UpdatedAt = now
		doc.Flags[flagKey] = def
		if value == nil {
			value = schema.FlagValue{"enabled": false}
		}
		doc.Values[flagKey] = value
		return nil
	})
}

// DeleteFlag removes one flag.
func (e *Engine) DeleteFlag(ctx context.Context, appID, profileID, flagKey string) (*HostedConfigurationVersion, error) {
	return e.EditFlags(ctx, appID, profileID, "Delete flag "+flagKey, func(doc *schema.Document) error {
		if _, ok := doc.Flags[flagKey]; !ok {
			return notFound("Flag", "Flag %s not found", flagKey)
		}
		delete(doc.Flags, flagKey)
		delete(doc.Values, flagKey)
		return nil
	})
}

// SetFlagEnabled turns a flag on or off. With an environment, only that
// environment is changed (through the flag's per-environment defaults);
// otherwise the default value is changed.
func (e *Engine) SetFlagEnabled(ctx context.Context, appID, profileID, flagKey, envName string, enabled bool) (*HostedConfigurationVersion, error) {
	state := "off"
	if enabled {
		state = "on"
	}
	desc := "Turn " + flagKey + " " + state
	if envName != "" {
		desc += " in " + envName
	}
	return e.EditFlags(ctx, appID, profileID, desc, func(doc *schema.Document) error {
		def, ok := doc.Flags[flagKey]
		if !ok {
			return notFound("Flag", "Flag %s not found", flagKey)
		}
		if envName == "" {
			v := schema.Merge(doc.Values[flagKey], schema.FlagValue{"enabled": enabled})
			doc.Values[flagKey] = v
			return nil
		}
		if def.OpenFlags == nil {
			def.OpenFlags = &schema.Targeting{}
		}
		if def.OpenFlags.Defaults == nil {
			def.OpenFlags.Defaults = map[string]schema.FlagValue{}
		}
		def.OpenFlags.Defaults[envName] = schema.Merge(def.OpenFlags.Defaults[envName], schema.FlagValue{"enabled": enabled})
		def.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
		doc.Flags[flagKey] = def
		return nil
	})
}

// Publish deploys a version of a profile to an environment, defaulting to
// the latest version and the OpenFlags.Instant strategy.
func (e *Engine) Publish(ctx context.Context, appID, envID, profileID string, version int, strategyID, description string) (*Deployment, error) {
	if version == 0 {
		v, err := e.LatestHostedConfigurationVersion(appID, profileID)
		if err != nil {
			return nil, err
		}
		if v == nil {
			return nil, badRequest("Configuration profile has no version to deploy")
		}
		version = v.VersionNumber
	}
	if strategyID == "" {
		strategyID = StrategyInstant
	}
	return e.StartDeployment(ctx, appID, envID, StartDeploymentInput{
		DeploymentStrategyId: strategyID, ConfigurationProfileId: profileID,
		ConfigurationVersion: itoa(version), Description: description,
	})
}

// DiffVersions compares two versions of a profile. For feature flag
// profiles the result lists flag-level changes; for freeform profiles a
// line diff. fromVersion 0 compares against an empty configuration.
func (e *Engine) DiffVersions(appID, profileID string, fromVersion, toVersion int) (*VersionDiff, error) {
	var out VersionDiff
	err := e.store.View(func(r kv.Reader) error {
		var p ConfigurationProfile
		if err := getProfile(r, appID, profileID, &p); err != nil {
			return err
		}
		var from, to []byte
		if fromVersion > 0 {
			v, err := getVersionNumber(r, appID, profileID, fromVersion)
			if err != nil {
				return err
			}
			from = v.Content
		}
		v, err := getVersionNumber(r, appID, profileID, toVersion)
		if err != nil {
			return err
		}
		to = v.Content
		out.From, out.To = fromVersion, toVersion
		if p.Type == schema.ProfileTypeFeatureFlags {
			var a, b *schema.Document
			if from != nil {
				a, _ = schema.Parse(from)
			}
			b, _ = schema.Parse(to)
			out.Flags = schema.DiffDocuments(a, b)
		}
		out.Lines = schema.DiffText(schema.PrettyJSON(from), schema.PrettyJSON(to))
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// VersionDiff is the result of DiffVersions.
type VersionDiff struct {
	From  int                 `json:"from"`
	To    int                 `json:"to"`
	Flags []schema.FlagChange `json:"flags,omitempty"`
	Lines []schema.DiffLine   `json:"lines"`
}

// MarshalJSONValue is a helper for templates and handlers.
func MarshalJSONValue(v any) string {
	data, _ := json.MarshalIndent(v, "", "  ")
	return string(data)
}
