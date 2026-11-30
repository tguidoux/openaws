package iam

import (
	"crypto/subtle"
	"sort"
	"strings"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
)

// Access key statuses.
const (
	StatusActive   = "Active"
	StatusInactive = "Inactive"
)

// AccessKey is the access key of an IAM user. The secret is stored because
// SigV4 verification needs it (like AWS); it is only returned by
// CreateAccessKey.
type AccessKey struct {
	AccessKeyID     string     `json:"AccessKeyId"`
	SecretAccessKey string     `json:"SecretAccessKey"`
	UserName        string     `json:"UserName"`
	Status          string     `json:"Status"`
	CreateDate      time.Time  `json:"CreateDate"`
	LastUsedDate    *time.Time `json:"LastUsedDate,omitempty"`
	LastUsedService string     `json:"LastUsedService,omitempty"`
	LastUsedRegion  string     `json:"LastUsedRegion,omitempty"`
}

func userAccessKeys(r kv.Reader, user string) ([]*AccessKey, error) {
	all, err := kv.ListJSON[*AccessKey](r, bucketKeys, "")
	if err != nil {
		return nil, err
	}
	out := []*AccessKey{}
	for _, k := range all {
		if strings.EqualFold(k.UserName, user) {
			out = append(out, k)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreateDate.Before(out[j].CreateDate) })
	return out, nil
}

// CreateAccessKey creates an access key for a user (at most two per user).
func (e *Engine) CreateAccessKey(user string) (*AccessKey, error) {
	var k *AccessKey
	return k, e.store.Update(func(tx kv.Tx) error {
		u, err := loadUser(tx, user)
		if err != nil {
			return err
		}
		keys, err := userAccessKeys(tx, u.UserName)
		if err != nil {
			return err
		}
		if len(keys) >= MaxAccessKeysPerUser {
			return errLimitExceeded("Cannot exceed quota for AccessKeysPerUser: %d", MaxAccessKeysPerUser)
		}
		k = &AccessKey{
			AccessKeyID: newUniqueID("AKIA", 16), SecretAccessKey: newSecret(),
			UserName: u.UserName, Status: StatusActive, CreateDate: e.now(),
		}
		return kv.PutJSON(tx, bucketKeys, k.AccessKeyID, k)
	})
}

// ImportAccessKey stores an access key with a given ID and secret for a
// user (startup seeding). It is a no-op when the key already exists for the
// same user.
func (e *Engine) ImportAccessKey(user, accessKeyID, secret string) error {
	return e.store.Update(func(tx kv.Tx) error {
		u, err := loadUser(tx, user)
		if err != nil {
			return err
		}
		if existing, err := getJSON[AccessKey](tx, bucketKeys, accessKeyID); err == nil {
			if strings.EqualFold(existing.UserName, u.UserName) {
				return nil
			}
			return errAlreadyExists("Access key %s already exists.", accessKeyID)
		}
		return kv.PutJSON(tx, bucketKeys, accessKeyID, &AccessKey{
			AccessKeyID: accessKeyID, SecretAccessKey: secret, UserName: u.UserName,
			Status: StatusActive, CreateDate: e.now(),
		})
	})
}

// ListAccessKeys lists the access keys of a user (without secrets).
func (e *Engine) ListAccessKeys(user string) ([]*AccessKey, error) {
	var keys []*AccessKey
	err := e.store.View(func(r kv.Reader) error {
		u, err := loadUser(r, user)
		if err != nil {
			return err
		}
		keys, err = userAccessKeys(r, u.UserName)
		return err
	})
	for _, k := range keys {
		k.SecretAccessKey = ""
	}
	return keys, err
}

func (e *Engine) loadUserKey(r kv.Reader, user, accessKeyID string) (*AccessKey, error) {
	k, err := getJSON[AccessKey](r, bucketKeys, accessKeyID)
	if isNotFound(err) || (err == nil && user != "" && !strings.EqualFold(k.UserName, user)) {
		return nil, errNoSuchEntity("The Access Key with id %s cannot be found.", accessKeyID)
	}
	return k, err
}

// UpdateAccessKey activates or deactivates an access key.
func (e *Engine) UpdateAccessKey(user, accessKeyID, status string) error {
	if status != StatusActive && status != StatusInactive {
		return errValidation("Status must be Active or Inactive")
	}
	return e.store.Update(func(tx kv.Tx) error {
		k, err := e.loadUserKey(tx, user, accessKeyID)
		if err != nil {
			return err
		}
		k.Status = status
		return kv.PutJSON(tx, bucketKeys, k.AccessKeyID, k)
	})
}

// DeleteAccessKey deletes an access key.
func (e *Engine) DeleteAccessKey(user, accessKeyID string) error {
	return e.store.Update(func(tx kv.Tx) error {
		if _, err := e.loadUserKey(tx, user, accessKeyID); err != nil {
			return err
		}
		return tx.Delete(bucketKeys, accessKeyID)
	})
}

// AccessKeyLastUsed returns the owner and last use of an access key.
func (e *Engine) AccessKeyLastUsed(accessKeyID string) (*AccessKey, error) {
	var k *AccessKey
	err := e.store.View(func(r kv.Reader) error {
		var err error
		k, err = e.loadUserKey(r, "", accessKeyID)
		return err
	})
	if k != nil {
		k.SecretAccessKey = ""
	}
	return k, err
}

// recordKeyUse records the last use of an access key at most once a minute.
func (e *Engine) recordKeyUse(k *AccessKey, service, region string) {
	now := e.now()
	if k.LastUsedDate != nil && now.Sub(*k.LastUsedDate) < time.Minute && k.LastUsedService == service {
		return
	}
	_ = e.store.Update(func(tx kv.Tx) error {
		cur, err := getJSON[AccessKey](tx, bucketKeys, k.AccessKeyID)
		if err != nil {
			return nil
		}
		cur.LastUsedDate, cur.LastUsedService, cur.LastUsedRegion = &now, service, region
		return kv.PutJSON(tx, bucketKeys, cur.AccessKeyID, cur)
	})
}

func secretsEqual(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}
