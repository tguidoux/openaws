package iam

import (
	"sort"
	"strings"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
)

// MaxRolesPerInstanceProfile is the AWS quota of roles in one instance
// profile.
const MaxRolesPerInstanceProfile = 1

// InstanceProfile is an IAM instance profile: a container for (at most) one
// role that EC2-style workloads pass to their instances.
type InstanceProfile struct {
	InstanceProfileName string    `json:"InstanceProfileName"`
	InstanceProfileID   string    `json:"InstanceProfileId"`
	Path                string    `json:"Path"`
	Arn                 string    `json:"Arn"`
	CreateDate          time.Time `json:"CreateDate"`
	Tags                []Tag     `json:"Tags,omitempty"`
	// RoleNames are the names of the roles in the profile.
	RoleNames []string `json:"Roles,omitempty"`
	// Roles are the roles of RoleNames, resolved when the profile is read.
	Roles []*Role `json:"-"`
}

// InstanceProfileARN returns the ARN of an instance profile.
func (e *Engine) InstanceProfileARN(path, name string) string {
	return e.arn("instance-profile", path, name)
}

// CreateInstanceProfileInput is the input of CreateInstanceProfile.
type CreateInstanceProfileInput struct {
	InstanceProfileName string
	Path                string
	Tags                []Tag
}

// CreateInstanceProfile creates an instance profile with no role.
func (e *Engine) CreateInstanceProfile(in CreateInstanceProfileInput) (*InstanceProfile, error) {
	if err := validateName("instanceProfileName", in.InstanceProfileName, 128); err != nil {
		return nil, err
	}
	path, err := normalizePath(in.Path)
	if err != nil {
		return nil, err
	}
	tags, err := mergeTags(nil, in.Tags)
	if err != nil {
		return nil, err
	}
	p := &InstanceProfile{
		InstanceProfileName: in.InstanceProfileName, InstanceProfileID: newUniqueID("AIPA", 17), Path: path,
		Arn: e.InstanceProfileARN(path, in.InstanceProfileName), CreateDate: e.now(), Tags: tags, Roles: []*Role{},
	}
	return p, e.store.Update(func(tx kv.Tx) error {
		if _, err := tx.Get(bucketInstanceProfiles, key(in.InstanceProfileName)); err == nil {
			return errAlreadyExists("Instance Profile %s already exists.", in.InstanceProfileName)
		}
		return kv.PutJSON(tx, bucketInstanceProfiles, key(in.InstanceProfileName), p)
	})
}

func loadInstanceProfile(r kv.Reader, name string) (*InstanceProfile, error) {
	p, err := getJSON[InstanceProfile](r, bucketInstanceProfiles, key(name))
	if isNotFound(err) {
		return nil, errNoSuchEntity("Instance Profile %s cannot be found.", name)
	}
	return p, err
}

// resolveRoles fills p.Roles from p.RoleNames (roles deleted behind the
// profile's back are skipped).
func resolveRoles(r kv.Reader, p *InstanceProfile) error {
	p.Roles = []*Role{}
	for _, name := range p.RoleNames {
		role, err := loadRole(r, name)
		if err != nil {
			if AsError(err).Code == "NoSuchEntity" {
				continue
			}
			return err
		}
		p.Roles = append(p.Roles, role)
	}
	return nil
}

// GetInstanceProfile returns an instance profile and its roles.
func (e *Engine) GetInstanceProfile(name string) (*InstanceProfile, error) {
	var p *InstanceProfile
	err := e.store.View(func(r kv.Reader) error {
		var err error
		if p, err = loadInstanceProfile(r, name); err != nil {
			return err
		}
		return resolveRoles(r, p)
	})
	return p, err
}

func listInstanceProfiles(r kv.Reader) ([]*InstanceProfile, error) {
	profiles, err := kv.ListJSON[*InstanceProfile](r, bucketInstanceProfiles, "")
	if err != nil {
		return nil, err
	}
	for _, p := range profiles {
		if err := resolveRoles(r, p); err != nil {
			return nil, err
		}
	}
	return profiles, nil
}

// ListInstanceProfiles lists instance profiles, optionally filtered by path
// prefix.
func (e *Engine) ListInstanceProfiles(pathPrefix string, p Page) ([]*InstanceProfile, string, error) {
	limit, err := pageLimit(p)
	if err != nil {
		return nil, "", err
	}
	prefix := normalizedPathPrefix(pathPrefix)
	var out []*InstanceProfile
	var next string
	err = e.store.View(func(r kv.Reader) error {
		var err error
		page, marker, err := listPage[InstanceProfile](r, bucketInstanceProfiles, p.Marker, limit, func(v *InstanceProfile) bool {
			return prefix == "" || strings.HasPrefix(v.Path, prefix)
		})
		if err != nil {
			return err
		}
		out = make([]*InstanceProfile, len(page))
		for i := range page {
			if err := resolveRoles(r, &page[i]); err != nil {
				return err
			}
			out[i] = &page[i]
		}
		next = marker
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	return out, next, nil
}

// ListInstanceProfilesForRole lists the instance profiles that contain a
// role.
func (e *Engine) ListInstanceProfilesForRole(role string, p Page) ([]*InstanceProfile, string, error) {
	var out []*InstanceProfile
	if err := e.store.View(func(r kv.Reader) error {
		rl, err := loadRole(r, role)
		if err != nil {
			return err
		}
		out, err = instanceProfilesForRole(r, rl.RoleName)
		if err != nil {
			return err
		}
		for _, p := range out {
			if err := resolveRoles(r, p); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return nil, "", err
	}
	sort.Slice(out, func(i, j int) bool { return key(out[i].InstanceProfileName) < key(out[j].InstanceProfileName) })
	return paginate(out, p)
}

func instanceProfilesForRole(r kv.Reader, role string) ([]*InstanceProfile, error) {
	profiles, err := kv.ListJSON[*InstanceProfile](r, bucketInstanceProfiles, "")
	if err != nil {
		return nil, err
	}
	out := []*InstanceProfile{}
	for _, p := range profiles {
		if containsFold(p.RoleNames, role) {
			out = append(out, p)
		}
	}
	return out, nil
}

// DeleteInstanceProfile deletes an instance profile. Like AWS, it fails while
// the profile still contains a role.
func (e *Engine) DeleteInstanceProfile(name string) error {
	return e.store.Update(func(tx kv.Tx) error {
		p, err := loadInstanceProfile(tx, name)
		if err != nil {
			return err
		}
		if len(p.RoleNames) > 0 {
			return errDeleteConflict("Cannot delete entity, must remove roles from instance profile first.")
		}
		return tx.Delete(bucketInstanceProfiles, key(p.InstanceProfileName))
	})
}

// AddRoleToInstanceProfile adds a role to an instance profile (at most one
// role per profile, as on AWS).
func (e *Engine) AddRoleToInstanceProfile(profile, role string) error {
	return e.store.Update(func(tx kv.Tx) error {
		p, err := loadInstanceProfile(tx, profile)
		if err != nil {
			return err
		}
		rl, err := loadRole(tx, role)
		if err != nil {
			return err
		}
		if len(p.RoleNames) >= MaxRolesPerInstanceProfile {
			return errLimitExceeded("Cannot exceed quota for InstanceSessionsPerInstanceProfile: %d", MaxRolesPerInstanceProfile)
		}
		p.RoleNames = append(p.RoleNames, rl.RoleName)
		return kv.PutJSON(tx, bucketInstanceProfiles, key(p.InstanceProfileName), p)
	})
}

// RemoveRoleFromInstanceProfile removes a role from an instance profile.
func (e *Engine) RemoveRoleFromInstanceProfile(profile, role string) error {
	return e.store.Update(func(tx kv.Tx) error {
		p, err := loadInstanceProfile(tx, profile)
		if err != nil {
			return err
		}
		var found bool
		if p.RoleNames, found = removeFold(p.RoleNames, role); !found {
			if _, err := loadRole(tx, role); err != nil {
				return err
			}
			return errNoSuchEntity("The role with name %s cannot be found in instance profile %s.", role, p.InstanceProfileName)
		}
		return kv.PutJSON(tx, bucketInstanceProfiles, key(p.InstanceProfileName), p)
	})
}

// TagInstanceProfile adds or replaces tags on an instance profile.
func (e *Engine) TagInstanceProfile(name string, tags []Tag) error {
	return e.updateInstanceProfile(name, func(p *InstanceProfile) (err error) {
		p.Tags, err = mergeTags(p.Tags, tags)
		return err
	})
}

// UntagInstanceProfile removes tags from an instance profile.
func (e *Engine) UntagInstanceProfile(name string, keys []string) error {
	return e.updateInstanceProfile(name, func(p *InstanceProfile) error {
		p.Tags = removeTags(p.Tags, keys)
		return nil
	})
}

func (e *Engine) updateInstanceProfile(name string, fn func(*InstanceProfile) error) error {
	return e.store.Update(func(tx kv.Tx) error {
		p, err := loadInstanceProfile(tx, name)
		if err != nil {
			return err
		}
		if err := fn(p); err != nil {
			return err
		}
		return kv.PutJSON(tx, bucketInstanceProfiles, key(p.InstanceProfileName), p)
	})
}

// roleInInstanceProfile reports whether a role still belongs to an instance
// profile (DeleteRole refuses to delete it).
func roleInInstanceProfile(r kv.Reader, role string) (bool, error) {
	profiles, err := instanceProfilesForRole(r, role)
	return len(profiles) > 0, err
}
