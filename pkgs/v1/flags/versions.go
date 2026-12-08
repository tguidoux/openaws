package flags

import (
	"context"
	"strconv"
	"strings"

	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
	"github.com/tguidoux/openaws/pkgs/v1/flags/schema"
)

// MaxContentSize is the maximum size of a hosted configuration version
// (AppConfig's default quota is 2 MB).
const MaxContentSize = 2 << 20

// CreateVersionInput are the parameters of CreateHostedConfigurationVersion.
type CreateVersionInput struct {
	Content     []byte
	ContentType string
	Description string
	// LatestVersionNumber, when set, must equal the profile's latest version
	// (optimistic locking).
	LatestVersionNumber *int
	VersionLabel        string
}

// validateContent runs the feature-flag schema (for feature flag profiles)
// and the profile's JSON_SCHEMA validators.
func validateContent(p *ConfigurationProfile, content []byte, contentType string) error {
	if p.Type == schema.ProfileTypeFeatureFlags {
		if !strings.HasPrefix(contentType, "application/json") {
			return badRequest("Feature flag configurations must use Content-Type application/json")
		}
		if _, err := schema.Parse(content); err != nil {
			return invalidConfiguration(err)
		}
	}
	for _, v := range p.Validators {
		if v.Type == "JSON_SCHEMA" {
			if err := schema.ValidateJSONSchema(v.Content, content); err != nil {
				return invalidConfiguration(err)
			}
		}
	}
	return nil
}

// CreateHostedConfigurationVersion stores a new immutable version.
func (e *Engine) CreateHostedConfigurationVersion(ctx context.Context, appID, profileID string, in CreateVersionInput) (*HostedConfigurationVersion, error) {
	if len(in.Content) > MaxContentSize {
		return nil, &Error{Code: CodePayloadTooLarge, Message: "Configuration content exceeds the 2 MB limit"}
	}
	if in.ContentType == "" {
		return nil, badRequest("ContentType is required")
	}
	if err := validateDescription(in.Description); err != nil {
		return nil, err
	}
	if len(in.VersionLabel) > 64 {
		return nil, badRequest("VersionLabel must be at most 64 characters")
	}
	if in.VersionLabel != "" && isDigits(in.VersionLabel) {
		return nil, badRequest("VersionLabel must not be a number")
	}
	var v HostedConfigurationVersion
	err := e.store.Update(func(tx kv.Tx) error {
		var p ConfigurationProfile
		if err := getProfile(tx, appID, profileID, &p); err != nil {
			return err
		}
		if err := validateContent(&p, in.Content, in.ContentType); err != nil {
			return err
		}
		latest, err := latestVersionNumber(tx, appID, profileID)
		if err != nil {
			return err
		}
		if in.LatestVersionNumber != nil && *in.LatestVersionNumber != latest {
			return conflict("LatestVersionNumber %d does not match the latest version %d", *in.LatestVersionNumber, latest)
		}
		n, err := nextCounter(tx, key("version", appID, profileID))
		if err != nil {
			return err
		}
		v = HostedConfigurationVersion{
			ApplicationId: appID, ConfigurationProfileId: profileID, VersionNumber: n,
			Description: in.Description, Content: in.Content, ContentType: in.ContentType,
			VersionLabel: in.VersionLabel, CreatedAt: NewTime(e.now()), CreatedBy: ActorFrom(ctx),
		}
		if err := kv.PutJSON(tx, bucketVersions, key(appID, profileID, numKey(n)), v); err != nil {
			return err
		}
		summary := auditf("created version %d of profile %q", n, p.Name)
		details := ""
		if p.Type == schema.ProfileTypeFeatureFlags {
			if prev, err := getVersionNumber(tx, appID, profileID, latest); err == nil {
				details = flagChangeSummary(prev.Content, in.Content)
			} else {
				details = flagChangeSummary(nil, in.Content)
			}
		}
		if in.Description != "" {
			summary += ": " + in.Description
		}
		return e.recordAudit(ctx, tx, AuditEvent{Action: "CreateHostedConfigurationVersion", ResourceType: "HostedConfigurationVersion",
			ResourceID: key(profileID, strconv.Itoa(n)), ApplicationId: appID, Summary: summary, Details: details})
	})
	if err != nil {
		return nil, err
	}
	return &v, nil
}

func flagChangeSummary(before, after []byte) string {
	var b, a *schema.Document
	if before != nil {
		b, _ = schema.Parse(before)
	}
	a, _ = schema.Parse(after)
	var parts []string
	for _, c := range schema.DiffDocuments(b, a) {
		parts = append(parts, c.Change+" "+c.Key)
	}
	return strings.Join(parts, ", ")
}

// latestVersionNumber returns the highest existing version number (0 when
// there is none).
func latestVersionNumber(r kv.Reader, appID, profileID string) (int, error) {
	entries, err := r.List(bucketVersions, key(appID, profileID)+"/")
	if err != nil || len(entries) == 0 {
		return 0, err
	}
	last := entries[len(entries)-1].Key
	return strconv.Atoi(last[strings.LastIndexByte(last, '/')+1:])
}

func getVersionNumber(r kv.Reader, appID, profileID string, n int) (*HostedConfigurationVersion, error) {
	var v HostedConfigurationVersion
	if err := kv.GetJSON(r, bucketVersions, key(appID, profileID, numKey(n)), &v); err != nil {
		if err == kv.ErrNotFound {
			return nil, notFound("HostedConfigurationVersion", "Hosted configuration version %d not found", n)
		}
		return nil, err
	}
	return &v, nil
}

// GetHostedConfigurationVersion returns one version with its content.
func (e *Engine) GetHostedConfigurationVersion(appID, profileID string, n int) (*HostedConfigurationVersion, error) {
	var v *HostedConfigurationVersion
	err := e.store.View(func(r kv.Reader) error {
		var p ConfigurationProfile
		if err := getProfile(r, appID, profileID, &p); err != nil {
			return err
		}
		var err error
		v, err = getVersionNumber(r, appID, profileID, n)
		return err
	})
	return v, err
}

// LatestHostedConfigurationVersion returns the newest version, or nil when
// the profile has none.
func (e *Engine) LatestHostedConfigurationVersion(appID, profileID string) (*HostedConfigurationVersion, error) {
	var v *HostedConfigurationVersion
	err := e.store.View(func(r kv.Reader) error {
		var p ConfigurationProfile
		if err := getProfile(r, appID, profileID, &p); err != nil {
			return err
		}
		n, err := latestVersionNumber(r, appID, profileID)
		if err != nil || n == 0 {
			return err
		}
		v, err = getVersionNumber(r, appID, profileID, n)
		return err
	})
	return v, err
}

// ListHostedConfigurationVersions lists versions newest first, without
// content. versionLabel filters by label (a trailing * matches a prefix).
func (e *Engine) ListHostedConfigurationVersions(appID, profileID, versionLabel string, maxResults int, nextToken string) (Page[HostedConfigurationVersion], error) {
	var out Page[HostedConfigurationVersion]
	err := e.store.View(func(r kv.Reader) error {
		var p ConfigurationProfile
		if err := getProfile(r, appID, profileID, &p); err != nil {
			return err
		}
		// Versions are numbered in creation order and listed newest first.
		// The content is not part of the listing.
		page, err := pageNewestFirst[HostedConfigurationVersion](r, bucketVersions, key(appID, profileID)+"/", nextToken, maxResults, func(v *HostedConfigurationVersion) bool {
			return labelMatches(versionLabel, v.VersionLabel)
		})
		if err != nil {
			return err
		}
		for i := range page.Items {
			page.Items[i].Content = nil
		}
		out = page
		return nil
	})
	return out, err
}

func labelMatches(filter, label string) bool {
	if filter == "" {
		return true
	}
	if strings.HasSuffix(filter, "*") {
		return strings.HasPrefix(label, strings.TrimSuffix(filter, "*"))
	}
	return filter == label
}

// DeleteHostedConfigurationVersion deletes a version. Like AppConfig, a
// version an environment still serves can be deleted: it disappears from the
// control plane, and the data plane keeps serving it until a new deployment
// replaces it.
func (e *Engine) DeleteHostedConfigurationVersion(ctx context.Context, appID, profileID string, n int) error {
	return e.store.Update(func(tx kv.Tx) error {
		v, err := getVersionNumber(tx, appID, profileID, n)
		if err != nil {
			var p ConfigurationProfile
			if perr := getProfile(tx, appID, profileID, &p); perr != nil {
				return perr
			}
			return err
		}
		served, err := versionServed(tx, appID, profileID, n)
		if err != nil {
			return err
		}
		if served {
			if err := kv.PutJSON(tx, bucketRetired, key(appID, profileID, numKey(n)), v); err != nil {
				return err
			}
		}
		if err := tx.Delete(bucketVersions, key(appID, profileID, numKey(n))); err != nil {
			return err
		}
		return e.recordAudit(ctx, tx, AuditEvent{Action: "DeleteHostedConfigurationVersion", ResourceType: "HostedConfigurationVersion",
			ResourceID: key(profileID, strconv.Itoa(n)), ApplicationId: appID, Summary: auditf("deleted version %d", n)})
	})
}

// versionServed reports whether an environment serves (or is rolling out)
// version n of a profile.
func versionServed(r kv.Reader, appID, profileID string, n int) (bool, error) {
	active, err := kv.ListJSON[activeConfig](r, bucketActive, appID+"/")
	if err != nil {
		return false, err
	}
	entries, err := r.List(bucketActive, appID+"/")
	if err != nil {
		return false, err
	}
	for i, a := range active {
		if strings.HasSuffix(entries[i].Key, "/"+profileID) && (a.StableVersion == n || a.TargetVersion == n) {
			return true, nil
		}
	}
	return false, nil
}

// getServedVersion returns a version for the data plane: an existing one, or
// a deleted one an environment still serves.
func getServedVersion(r kv.Reader, appID, profileID string, n int) (*HostedConfigurationVersion, error) {
	v, err := getVersionNumber(r, appID, profileID, n)
	if err == nil || !IsNotFound(err) {
		return v, err
	}
	var retired HostedConfigurationVersion
	if gerr := kv.GetJSON(r, bucketRetired, key(appID, profileID, numKey(n)), &retired); gerr != nil {
		return nil, err
	}
	return &retired, nil
}

// resolveVersion resolves a ConfigurationVersion string (a version number
// or a version label) to a hosted version.
func resolveVersion(r kv.Reader, appID, profileID, version string) (*HostedConfigurationVersion, error) {
	if n, err := strconv.Atoi(version); err == nil {
		return getVersionNumber(r, appID, profileID, n)
	}
	all, err := kv.ListJSON[HostedConfigurationVersion](r, bucketVersions, key(appID, profileID)+"/")
	if err != nil {
		return nil, err
	}
	for i := len(all) - 1; i >= 0; i-- {
		if all[i].VersionLabel == version {
			return &all[i], nil
		}
	}
	return nil, notFound("HostedConfigurationVersion", "Hosted configuration version %s not found", version)
}

// ValidateConfiguration validates a stored version against the profile's
// validators (and the feature-flag schema).
func (e *Engine) ValidateConfiguration(appID, profileID, version string) error {
	return e.store.View(func(r kv.Reader) error {
		var p ConfigurationProfile
		if err := getProfile(r, appID, profileID, &p); err != nil {
			return err
		}
		v, err := resolveVersion(r, appID, profileID, version)
		if err != nil {
			return err
		}
		return validateContent(&p, v.Content, v.ContentType)
	})
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
