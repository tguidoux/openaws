package ecr

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/tguidoux/openaws/pkgs/v1/common/iampolicy"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
)

// ---------------------------------------------------------------------------
// Repository policies
// ---------------------------------------------------------------------------

// SetRepositoryPolicy stores the resource policy of a repository. The
// document must be a valid IAM policy.
func (e *Engine) SetRepositoryPolicy(ctx context.Context, repo, policy string, force bool) error {
	if policy == "" {
		return badRequest("The policy document is required")
	}
	if !force {
		if _, err := iampolicy.Parse(policy, iampolicy.ResourcePolicy); err != nil {
			return badRequest("The repository policy is not valid: %v", err)
		}
	}
	return e.store.Update(func(tx kv.Tx) error {
		if _, err := getRepositoryTx(tx, repo, e.opts.AccountID); err != nil {
			return err
		}
		return tx.Put(bucketPolicies, repoKey(repo), []byte(policy))
	})
}

// GetRepositoryPolicy returns the resource policy of a repository.
func (e *Engine) GetRepositoryPolicy(ctx context.Context, repo string) (string, error) {
	var policy string
	err := e.store.View(func(r kv.Reader) error {
		if _, err := getRepository(r, repo); err != nil {
			return err
		}
		data, err := r.Get(bucketPolicies, repoKey(repo))
		if err == kv.ErrNotFound {
			return notFound(CodePolicyNotFound, "The repository policy does not exist for the repository with name %q in the registry with id %s", repo, e.opts.AccountID)
		}
		if err != nil {
			return err
		}
		policy = string(data)
		return nil
	})
	return policy, err
}

// DeleteRepositoryPolicy removes the resource policy of a repository.
func (e *Engine) DeleteRepositoryPolicy(ctx context.Context, repo string) error {
	return e.store.Update(func(tx kv.Tx) error {
		if _, err := getRepositoryTx(tx, repo, e.opts.AccountID); err != nil {
			return err
		}
		if _, err := tx.Get(bucketPolicies, repoKey(repo)); err == kv.ErrNotFound {
			return notFound(CodePolicyNotFound, "The repository policy does not exist for the repository with name %q in the registry with id %s", repo, e.opts.AccountID)
		}
		return tx.Delete(bucketPolicies, repoKey(repo))
	})
}

// RepositoryPolicy returns the stored resource policy of a repository (used
// by the IAM authorizer; empty when there is none).
func (e *Engine) RepositoryPolicy(ctx context.Context, repo string) string {
	var policy string
	_ = e.store.View(func(r kv.Reader) error {
		data, err := r.Get(bucketPolicies, repoKey(repo))
		if err == nil {
			policy = string(data)
		}
		return nil
	})
	return policy
}

// ---------------------------------------------------------------------------
// Registry policy and settings
// ---------------------------------------------------------------------------

// registryKeys are the singleton keys of the registry settings.
const (
	keyRegistryPolicy    = "policy"
	keyReplicationConfig = "replication"
	keyScanningConfig    = "scanning"
	keyEncryptionConfig  = "encryption"
)

// DescribeRegistry returns the registry settings.
func (e *Engine) DescribeRegistry(ctx context.Context) (*RegistrySettings, error) {
	settings := &RegistrySettings{
		RegistryID:     e.opts.AccountID,
		RegistryArn:    e.RegistryArn(),
		EncryptionType: "AES256",
	}
	err := e.store.View(func(r kv.Reader) error {
		if data, err := r.Get(bucketRegistry, keyRegistryPolicy); err == nil {
			settings.Policy = string(data)
		}
		if data, err := r.Get(bucketRegistry, keyReplicationConfig); err == nil {
			settings.ReplicationConfig = string(data)
		}
		if data, err := r.Get(bucketRegistry, keyScanningConfig); err == nil {
			var s struct {
				ScanType  string     `json:"scanType"`
				ScanRules []ScanRule `json:"scanRules"`
			}
			if json.Unmarshal(data, &s) == nil {
				settings.ScanType = s.ScanType
				settings.ScanRules = s.ScanRules
			}
		}
		if data, err := r.Get(bucketRegistry, keyEncryptionConfig); err == nil {
			var s struct {
				EncryptionType   string `json:"encryptionType"`
				EncryptionKMSKey string `json:"encryptionKmsKey"`
			}
			if json.Unmarshal(data, &s) == nil {
				settings.EncryptionType = s.EncryptionType
				settings.EncryptionKMSKey = s.EncryptionKMSKey
			}
		}
		return nil
	})
	return settings, err
}

// PutRegistryPolicy stores the registry policy document.
func (e *Engine) PutRegistryPolicy(ctx context.Context, policy string) error {
	if policy == "" {
		return badRequest("The policy document is required")
	}
	if _, err := iampolicy.Parse(policy, iampolicy.ResourcePolicy); err != nil {
		return badRequest("The registry policy is not valid: %v", err)
	}
	return e.store.Update(func(tx kv.Tx) error {
		return tx.Put(bucketRegistry, keyRegistryPolicy, []byte(policy))
	})
}

// GetRegistryPolicy returns the registry policy document.
func (e *Engine) GetRegistryPolicy(ctx context.Context) (string, error) {
	var policy string
	err := e.store.View(func(r kv.Reader) error {
		data, err := r.Get(bucketRegistry, keyRegistryPolicy)
		if err == kv.ErrNotFound {
			return notFound(CodeRegistryPolicyNotFound, "The registry policy does not exist")
		}
		if err != nil {
			return err
		}
		policy = string(data)
		return nil
	})
	return policy, err
}

// DeleteRegistryPolicy removes the registry policy document.
func (e *Engine) DeleteRegistryPolicy(ctx context.Context) error {
	return e.store.Update(func(tx kv.Tx) error {
		if _, err := tx.Get(bucketRegistry, keyRegistryPolicy); err == kv.ErrNotFound {
			return notFound(CodeRegistryPolicyNotFound, "The registry policy does not exist")
		}
		return tx.Delete(bucketRegistry, keyRegistryPolicy)
	})
}

// PutReplicationConfiguration stores the replication configuration
// document (stored only; no replication is performed).
func (e *Engine) PutReplicationConfiguration(ctx context.Context, config string) error {
	if config == "" {
		return badRequest("The replication configuration is required")
	}
	var doc struct {
		Rules []any `json:"rules"`
	}
	if err := json.Unmarshal([]byte(config), &doc); err != nil {
		return badRequest("The replication configuration is not valid JSON: %v", err)
	}
	return e.store.Update(func(tx kv.Tx) error {
		return tx.Put(bucketRegistry, keyReplicationConfig, []byte(config))
	})
}

// GetReplicationConfiguration returns the stored replication configuration.
func (e *Engine) GetReplicationConfiguration(ctx context.Context) (string, error) {
	var config string
	err := e.store.View(func(r kv.Reader) error {
		data, err := r.Get(bucketRegistry, keyReplicationConfig)
		if err == kv.ErrNotFound {
			return notFound(CodeReplicationNotFound, "The replication configuration does not exist")
		}
		if err != nil {
			return err
		}
		config = string(data)
		return nil
	})
	return config, err
}

// PutRegistryScanningConfiguration stores the registry scanning rules.
func (e *Engine) PutRegistryScanningConfiguration(ctx context.Context, scanType string, rules []ScanRule) error {
	if scanType == "" {
		scanType = "BASIC"
	}
	if scanType != "BASIC" && scanType != "ENHANCED" {
		return badRequest("Invalid scan type %q: must be BASIC or ENHANCED", scanType)
	}
	doc, err := json.Marshal(struct {
		ScanType  string     `json:"scanType"`
		ScanRules []ScanRule `json:"scanRules"`
	}{ScanType: scanType, ScanRules: rules})
	if err != nil {
		return err
	}
	return e.store.Update(func(tx kv.Tx) error {
		return tx.Put(bucketRegistry, keyScanningConfig, doc)
	})
}

// GetRegistryScanningConfiguration returns the registry scanning rules.
func (e *Engine) GetRegistryScanningConfiguration(ctx context.Context) (string, []ScanRule, error) {
	var scanType string
	var rules []ScanRule
	err := e.store.View(func(r kv.Reader) error {
		data, err := r.Get(bucketRegistry, keyScanningConfig)
		if err == kv.ErrNotFound {
			return nil
		}
		if err != nil {
			return err
		}
		var s struct {
			ScanType  string     `json:"scanType"`
			ScanRules []ScanRule `json:"scanRules"`
		}
		if err := json.Unmarshal(data, &s); err != nil {
			return fmt.Errorf("decoding scanning configuration: %w", err)
		}
		scanType, rules = s.ScanType, s.ScanRules
		return nil
	})
	return scanType, rules, err
}
