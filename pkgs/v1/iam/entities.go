package iam

import (
	"errors"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
)

// PolicyHolder is the part of users, groups and roles that carries
// policies: inline policies (name -> document) and attached managed policy
// ARNs.
type PolicyHolder struct {
	InlinePolicies   map[string]string `json:"InlinePolicies,omitempty"`
	AttachedPolicies []string          `json:"AttachedPolicies,omitempty"`
}

// User is an IAM user.
type User struct {
	PolicyHolder
	UserName            string    `json:"UserName"`
	UserID              string    `json:"UserId"`
	Path                string    `json:"Path"`
	Arn                 string    `json:"Arn"`
	CreateDate          time.Time `json:"CreateDate"`
	Tags                []Tag     `json:"Tags,omitempty"`
	PermissionsBoundary string    `json:"PermissionsBoundary,omitempty"`
	// Groups are the names of the groups the user belongs to.
	Groups []string `json:"Groups,omitempty"`
}

// Group is an IAM group.
type Group struct {
	PolicyHolder
	GroupName  string    `json:"GroupName"`
	GroupID    string    `json:"GroupId"`
	Path       string    `json:"Path"`
	Arn        string    `json:"Arn"`
	CreateDate time.Time `json:"CreateDate"`
}

// Role is an IAM role.
type Role struct {
	PolicyHolder
	RoleName                 string     `json:"RoleName"`
	RoleID                   string     `json:"RoleId"`
	Path                     string     `json:"Path"`
	Arn                      string     `json:"Arn"`
	CreateDate               time.Time  `json:"CreateDate"`
	AssumeRolePolicyDocument string     `json:"AssumeRolePolicyDocument"`
	Description              string     `json:"Description,omitempty"`
	MaxSessionDuration       int        `json:"MaxSessionDuration"`
	Tags                     []Tag      `json:"Tags,omitempty"`
	PermissionsBoundary      string     `json:"PermissionsBoundary,omitempty"`
	LastUsedDate             *time.Time `json:"LastUsedDate,omitempty"`
	LastUsedRegion           string     `json:"LastUsedRegion,omitempty"`
}

// Entity kinds that hold policies.
const (
	KindUser  = "user"
	KindGroup = "group"
	KindRole  = "role"
)

func bucketOf(kind string) string {
	switch kind {
	case KindUser:
		return bucketUsers
	case KindGroup:
		return bucketGroups
	default:
		return bucketRoles
	}
}

func notFoundEntity(kind, name string) error {
	switch kind {
	case KindUser:
		return errNoSuchEntity("The user with name %s cannot be found.", name)
	case KindGroup:
		return errNoSuchEntity("The group with name %s cannot be found.", name)
	default:
		return errNoSuchEntity("The role with name %s cannot be found.", name)
	}
}

// ---------------------------------------------------------------------------
// Users
// ---------------------------------------------------------------------------

// CreateUserInput is the input of CreateUser.
type CreateUserInput struct {
	UserName            string
	Path                string
	PermissionsBoundary string
	Tags                []Tag
}

// CreateUser creates a user.
func (e *Engine) CreateUser(in CreateUserInput) (*User, error) {
	if err := validateName("userName", in.UserName, 64); err != nil {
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
	u := &User{
		UserName: in.UserName, UserID: newUniqueID("AIDA", 17), Path: path,
		Arn: e.UserARN(path, in.UserName), CreateDate: e.now(), Tags: tags,
	}
	return u, e.store.Update(func(tx kv.Tx) error {
		if _, err := tx.Get(bucketUsers, key(in.UserName)); err == nil {
			return errAlreadyExists("User with name %s already exists.", in.UserName)
		}
		if in.PermissionsBoundary != "" {
			if _, err := e.loadManagedPolicy(tx, in.PermissionsBoundary); err != nil {
				return err
			}
			u.PermissionsBoundary = in.PermissionsBoundary
		}
		return kv.PutJSON(tx, bucketUsers, key(in.UserName), u)
	})
}

// GetUser returns a user.
func (e *Engine) GetUser(name string) (*User, error) {
	var u *User
	err := e.store.View(func(r kv.Reader) error {
		var err error
		u, err = loadUser(r, name)
		return err
	})
	return u, err
}

func loadUser(r kv.Reader, name string) (*User, error) {
	u, err := getJSON[User](r, bucketUsers, key(name))
	if isNotFound(err) {
		return nil, notFoundEntity(KindUser, name)
	}
	return u, err
}

// ListUsers lists users, optionally filtered by path prefix.
func (e *Engine) ListUsers(pathPrefix string, p Page) ([]*User, string, error) {
	limit, err := pageLimit(p)
	if err != nil {
		return nil, "", err
	}
	prefix := normalizedPathPrefix(pathPrefix)
	var out []*User
	var next string
	err = e.store.View(func(r kv.Reader) error {
		var err error
		page, marker, err := listPage[User](r, bucketUsers, p.Marker, limit, func(v *User) bool {
			return prefix == "" || strings.HasPrefix(v.Path, prefix)
		})
		if err != nil {
			return err
		}
		out = make([]*User, len(page))
		for i := range page {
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

// UpdateUser renames a user and/or changes its path.
func (e *Engine) UpdateUser(name, newName, newPath string) error {
	return e.store.Update(func(tx kv.Tx) error {
		u, err := loadUser(tx, name)
		if err != nil {
			return err
		}
		if newPath != "" {
			if u.Path, err = normalizePath(newPath); err != nil {
				return err
			}
		}
		if newName != "" && newName != u.UserName {
			if err := validateName("newUserName", newName, 64); err != nil {
				return err
			}
			if !strings.EqualFold(newName, u.UserName) {
				if _, err := tx.Get(bucketUsers, key(newName)); err == nil {
					return errAlreadyExists("User with name %s already exists.", newName)
				}
			}
			if err := tx.Delete(bucketUsers, key(u.UserName)); err != nil {
				return err
			}
			keys, err := kv.ListJSON[*AccessKey](tx, bucketKeys, "")
			if err != nil {
				return err
			}
			for _, k := range keys {
				if strings.EqualFold(k.UserName, u.UserName) {
					k.UserName = newName
					if err := kv.PutJSON(tx, bucketKeys, k.AccessKeyID, k); err != nil {
						return err
					}
				}
			}
			u.UserName = newName
		}
		u.Arn = e.UserARN(u.Path, u.UserName)
		return kv.PutJSON(tx, bucketUsers, key(u.UserName), u)
	})
}

// DeleteUser deletes a user. Like AWS, it fails while the user still has
// access keys, inline or attached policies or group memberships.
func (e *Engine) DeleteUser(name string) error {
	return e.store.Update(func(tx kv.Tx) error {
		u, err := loadUser(tx, name)
		if err != nil {
			return err
		}
		keys, err := userAccessKeys(tx, u.UserName)
		if err != nil {
			return err
		}
		switch {
		case len(keys) > 0:
			return errDeleteConflict("Cannot delete entity, must delete access keys first.")
		case len(u.InlinePolicies) > 0:
			return errDeleteConflict("Cannot delete entity, must delete policies first.")
		case len(u.AttachedPolicies) > 0:
			return errDeleteConflict("Cannot delete entity, must detach all policies first.")
		case len(u.Groups) > 0:
			return errDeleteConflict("Cannot delete entity, must remove users from group first.")
		}
		return tx.Delete(bucketUsers, key(u.UserName))
	})
}

// ---------------------------------------------------------------------------
// Groups
// ---------------------------------------------------------------------------

// CreateGroup creates a group.
func (e *Engine) CreateGroup(name, path string) (*Group, error) {
	if err := validateName("groupName", name, 128); err != nil {
		return nil, err
	}
	path, err := normalizePath(path)
	if err != nil {
		return nil, err
	}
	g := &Group{GroupName: name, GroupID: newUniqueID("AGPA", 17), Path: path, Arn: e.GroupARN(path, name), CreateDate: e.now()}
	return g, e.store.Update(func(tx kv.Tx) error {
		if _, err := tx.Get(bucketGroups, key(name)); err == nil {
			return errAlreadyExists("Group with name %s already exists.", name)
		}
		return kv.PutJSON(tx, bucketGroups, key(name), g)
	})
}

func loadGroup(r kv.Reader, name string) (*Group, error) {
	g, err := getJSON[Group](r, bucketGroups, key(name))
	if isNotFound(err) {
		return nil, notFoundEntity(KindGroup, name)
	}
	return g, err
}

// GetGroup returns a group and its members.
func (e *Engine) GetGroup(name string, p Page) (*Group, []*User, string, error) {
	var g *Group
	var members []*User
	if err := e.store.View(func(r kv.Reader) error {
		var err error
		if g, err = loadGroup(r, name); err != nil {
			return err
		}
		members, err = groupMembers(r, g.GroupName)
		return err
	}); err != nil {
		return nil, nil, "", err
	}
	page, marker, err := paginate(members, p)
	return g, page, marker, err
}

func groupMembers(r kv.Reader, group string) ([]*User, error) {
	users, err := kv.ListJSON[*User](r, bucketUsers, "")
	if err != nil {
		return nil, err
	}
	out := []*User{}
	for _, u := range users {
		if containsFold(u.Groups, group) {
			out = append(out, u)
		}
	}
	return out, nil
}

// ListGroups lists groups.
func (e *Engine) ListGroups(pathPrefix string, p Page) ([]*Group, string, error) {
	limit, err := pageLimit(p)
	if err != nil {
		return nil, "", err
	}
	prefix := normalizedPathPrefix(pathPrefix)
	var out []*Group
	var next string
	err = e.store.View(func(r kv.Reader) error {
		var err error
		page, marker, err := listPage[Group](r, bucketGroups, p.Marker, limit, func(v *Group) bool {
			return prefix == "" || strings.HasPrefix(v.Path, prefix)
		})
		if err != nil {
			return err
		}
		out = make([]*Group, len(page))
		for i := range page {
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

// UpdateGroup renames a group and/or changes its path.
func (e *Engine) UpdateGroup(name, newName, newPath string) error {
	return e.store.Update(func(tx kv.Tx) error {
		g, err := loadGroup(tx, name)
		if err != nil {
			return err
		}
		if newPath != "" {
			if g.Path, err = normalizePath(newPath); err != nil {
				return err
			}
		}
		if newName != "" && newName != g.GroupName {
			if err := validateName("newGroupName", newName, 128); err != nil {
				return err
			}
			if !strings.EqualFold(newName, g.GroupName) {
				if _, err := tx.Get(bucketGroups, key(newName)); err == nil {
					return errAlreadyExists("Group with name %s already exists.", newName)
				}
			}
			members, err := groupMembers(tx, g.GroupName)
			if err != nil {
				return err
			}
			for _, u := range members {
				u.Groups, _ = removeFold(u.Groups, g.GroupName)
				u.Groups = append(u.Groups, newName)
				if err := kv.PutJSON(tx, bucketUsers, key(u.UserName), u); err != nil {
					return err
				}
			}
			if err := tx.Delete(bucketGroups, key(g.GroupName)); err != nil {
				return err
			}
			g.GroupName = newName
		}
		g.Arn = e.GroupARN(g.Path, g.GroupName)
		return kv.PutJSON(tx, bucketGroups, key(g.GroupName), g)
	})
}

// DeleteGroup deletes a group with no members and no policies.
func (e *Engine) DeleteGroup(name string) error {
	return e.store.Update(func(tx kv.Tx) error {
		g, err := loadGroup(tx, name)
		if err != nil {
			return err
		}
		members, err := groupMembers(tx, g.GroupName)
		if err != nil {
			return err
		}
		switch {
		case len(members) > 0:
			return errDeleteConflict("Cannot delete entity, must remove users from group first.")
		case len(g.InlinePolicies) > 0:
			return errDeleteConflict("Cannot delete entity, must delete policies first.")
		case len(g.AttachedPolicies) > 0:
			return errDeleteConflict("Cannot delete entity, must detach all policies first.")
		}
		return tx.Delete(bucketGroups, key(g.GroupName))
	})
}

// AddUserToGroup adds a user to a group.
func (e *Engine) AddUserToGroup(group, user string) error {
	return e.store.Update(func(tx kv.Tx) error {
		g, err := loadGroup(tx, group)
		if err != nil {
			return err
		}
		u, err := loadUser(tx, user)
		if err != nil {
			return err
		}
		if containsFold(u.Groups, g.GroupName) {
			return nil
		}
		if len(u.Groups) >= MaxGroupsPerUser {
			return errLimitExceeded("Cannot exceed quota for GroupsPerUser: %d", MaxGroupsPerUser)
		}
		u.Groups = append(u.Groups, g.GroupName)
		return kv.PutJSON(tx, bucketUsers, key(u.UserName), u)
	})
}

// RemoveUserFromGroup removes a user from a group.
func (e *Engine) RemoveUserFromGroup(group, user string) error {
	return e.store.Update(func(tx kv.Tx) error {
		g, err := loadGroup(tx, group)
		if err != nil {
			return err
		}
		u, err := loadUser(tx, user)
		if err != nil {
			return err
		}
		var found bool
		if u.Groups, found = removeFold(u.Groups, g.GroupName); !found {
			return errNoSuchEntity("User %s is not in group %s.", u.UserName, g.GroupName)
		}
		return kv.PutJSON(tx, bucketUsers, key(u.UserName), u)
	})
}

// ListGroupsForUser lists the groups of a user.
func (e *Engine) ListGroupsForUser(user string, p Page) ([]*Group, string, error) {
	var groups []*Group
	if err := e.store.View(func(r kv.Reader) error {
		u, err := loadUser(r, user)
		if err != nil {
			return err
		}
		for _, name := range u.Groups {
			g, err := loadGroup(r, name)
			if err != nil {
				continue
			}
			groups = append(groups, g)
		}
		return nil
	}); err != nil {
		return nil, "", err
	}
	sort.Slice(groups, func(i, j int) bool { return key(groups[i].GroupName) < key(groups[j].GroupName) })
	return paginate(groups, p)
}

// ---------------------------------------------------------------------------
// Roles
// ---------------------------------------------------------------------------

// CreateRoleInput is the input of CreateRole.
type CreateRoleInput struct {
	RoleName                 string
	Path                     string
	AssumeRolePolicyDocument string
	Description              string
	MaxSessionDuration       int
	PermissionsBoundary      string
	Tags                     []Tag
}

func validateSessionDuration(seconds int) error {
	if seconds < 3600 || seconds > 43200 {
		return errValidation("MaxSessionDuration must be between 3600 and 43200 seconds")
	}
	return nil
}

// CreateRole creates a role.
func (e *Engine) CreateRole(in CreateRoleInput) (*Role, error) {
	if err := validateName("roleName", in.RoleName, 64); err != nil {
		return nil, err
	}
	path, err := normalizePath(in.Path)
	if err != nil {
		return nil, err
	}
	if err := validateTrustPolicy(in.AssumeRolePolicyDocument); err != nil {
		return nil, err
	}
	if in.MaxSessionDuration == 0 {
		in.MaxSessionDuration = 3600
	}
	if err := validateSessionDuration(in.MaxSessionDuration); err != nil {
		return nil, err
	}
	if len(in.Description) > 1000 {
		return nil, errValidation("Description must be at most 1000 characters")
	}
	tags, err := mergeTags(nil, in.Tags)
	if err != nil {
		return nil, err
	}
	role := &Role{
		RoleName: in.RoleName, RoleID: newUniqueID("AROA", 17), Path: path, Arn: e.RoleARN(path, in.RoleName),
		CreateDate: e.now(), AssumeRolePolicyDocument: in.AssumeRolePolicyDocument, Description: in.Description,
		MaxSessionDuration: in.MaxSessionDuration, Tags: tags,
	}
	return role, e.store.Update(func(tx kv.Tx) error {
		if _, err := tx.Get(bucketRoles, key(in.RoleName)); err == nil {
			return errAlreadyExists("Role with name %s already exists.", in.RoleName)
		}
		if in.PermissionsBoundary != "" {
			if _, err := e.loadManagedPolicy(tx, in.PermissionsBoundary); err != nil {
				return err
			}
			role.PermissionsBoundary = in.PermissionsBoundary
		}
		return kv.PutJSON(tx, bucketRoles, key(in.RoleName), role)
	})
}

func validateTrustPolicy(doc string) error {
	if doc == "" {
		return errValidation("AssumeRolePolicyDocument is required")
	}
	d, err := parseResourcePolicy(doc)
	if err != nil {
		return err
	}
	for _, s := range d.Statement {
		for _, a := range append(append([]string{}, s.Action...), s.NotAction...) {
			if !strings.HasPrefix(strings.ToLower(a), "sts:") && a != "*" {
				return errMalformedPolicy("AssumeRolePolicy policy may only specify STS AssumeRole actions.")
			}
		}
		if len(s.Resource) > 0 || len(s.NotResource) > 0 {
			return errMalformedPolicy("Has prohibited field Resource.")
		}
	}
	return nil
}

func loadRole(r kv.Reader, name string) (*Role, error) {
	role, err := getJSON[Role](r, bucketRoles, key(name))
	if isNotFound(err) {
		return nil, notFoundEntity(KindRole, name)
	}
	return role, err
}

// GetRole returns a role.
func (e *Engine) GetRole(name string) (*Role, error) {
	var role *Role
	err := e.store.View(func(r kv.Reader) error {
		var err error
		role, err = loadRole(r, name)
		return err
	})
	return role, err
}

// ListRoles lists roles.
func (e *Engine) ListRoles(pathPrefix string, p Page) ([]*Role, string, error) {
	limit, err := pageLimit(p)
	if err != nil {
		return nil, "", err
	}
	prefix := normalizedPathPrefix(pathPrefix)
	var out []*Role
	var next string
	err = e.store.View(func(r kv.Reader) error {
		var err error
		page, marker, err := listPage[Role](r, bucketRoles, p.Marker, limit, func(v *Role) bool {
			return prefix == "" || strings.HasPrefix(v.Path, prefix)
		})
		if err != nil {
			return err
		}
		out = make([]*Role, len(page))
		for i := range page {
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

// UpdateRole updates the description and/or maximum session duration.
func (e *Engine) UpdateRole(name string, description *string, maxSessionDuration int) (*Role, error) {
	var role *Role
	return role, e.store.Update(func(tx kv.Tx) error {
		var err error
		if role, err = loadRole(tx, name); err != nil {
			return err
		}
		if description != nil {
			if len(*description) > 1000 {
				return errValidation("Description must be at most 1000 characters")
			}
			role.Description = *description
		}
		if maxSessionDuration != 0 {
			if err := validateSessionDuration(maxSessionDuration); err != nil {
				return err
			}
			role.MaxSessionDuration = maxSessionDuration
		}
		return kv.PutJSON(tx, bucketRoles, key(role.RoleName), role)
	})
}

// UpdateAssumeRolePolicy replaces the trust policy of a role.
func (e *Engine) UpdateAssumeRolePolicy(name, doc string) error {
	if err := validateTrustPolicy(doc); err != nil {
		return err
	}
	return e.store.Update(func(tx kv.Tx) error {
		role, err := loadRole(tx, name)
		if err != nil {
			return err
		}
		role.AssumeRolePolicyDocument = doc
		return kv.PutJSON(tx, bucketRoles, key(role.RoleName), role)
	})
}

// DeleteRole deletes a role with no policies that is in no instance profile.
func (e *Engine) DeleteRole(name string) error {
	return e.store.Update(func(tx kv.Tx) error {
		role, err := loadRole(tx, name)
		if err != nil {
			return err
		}
		inProfile, err := roleInInstanceProfile(tx, role.RoleName)
		if err != nil {
			return err
		}
		switch {
		case inProfile:
			return errDeleteConflict("Cannot delete entity, must remove roles from instance profile first.")
		case len(role.InlinePolicies) > 0:
			return errDeleteConflict("Cannot delete entity, must delete policies first.")
		case len(role.AttachedPolicies) > 0:
			return errDeleteConflict("Cannot delete entity, must detach all policies first.")
		}
		return tx.Delete(bucketRoles, key(role.RoleName))
	})
}

// ---------------------------------------------------------------------------
// Tags and permissions boundaries (users and roles)
// ---------------------------------------------------------------------------

// TagUser adds or replaces tags on a user.
func (e *Engine) TagUser(name string, tags []Tag) error {
	return e.updateUser(name, func(u *User) (err error) {
		u.Tags, err = mergeTags(u.Tags, tags)
		return err
	})
}

// UntagUser removes tags from a user.
func (e *Engine) UntagUser(name string, keys []string) error {
	return e.updateUser(name, func(u *User) error {
		u.Tags = removeTags(u.Tags, keys)
		return nil
	})
}

// TagRole adds or replaces tags on a role.
func (e *Engine) TagRole(name string, tags []Tag) error {
	return e.updateRole(name, func(r *Role) (err error) {
		r.Tags, err = mergeTags(r.Tags, tags)
		return err
	})
}

// UntagRole removes tags from a role.
func (e *Engine) UntagRole(name string, keys []string) error {
	return e.updateRole(name, func(r *Role) error {
		r.Tags = removeTags(r.Tags, keys)
		return nil
	})
}

// PutPermissionsBoundary sets (arn != "") or removes (arn == "") the
// permissions boundary of a user or role.
func (e *Engine) PutPermissionsBoundary(kind, name, arn string) error {
	return e.store.Update(func(tx kv.Tx) error {
		if arn != "" {
			if _, err := e.loadManagedPolicy(tx, arn); err != nil {
				return err
			}
		}
		switch kind {
		case KindUser:
			u, err := loadUser(tx, name)
			if err != nil {
				return err
			}
			if err := trackBoundaryUse(tx, u.PermissionsBoundary, arn); err != nil {
				return err
			}
			u.PermissionsBoundary = arn
			return kv.PutJSON(tx, bucketUsers, key(u.UserName), u)
		case KindRole:
			r, err := loadRole(tx, name)
			if err != nil {
				return err
			}
			if err := trackBoundaryUse(tx, r.PermissionsBoundary, arn); err != nil {
				return err
			}
			r.PermissionsBoundary = arn
			return kv.PutJSON(tx, bucketRoles, key(r.RoleName), r)
		}
		return errInvalidInput("permissions boundaries apply to users and roles")
	})
}

func (e *Engine) updateUser(name string, fn func(*User) error) error {
	return e.store.Update(func(tx kv.Tx) error {
		u, err := loadUser(tx, name)
		if err != nil {
			return err
		}
		if err := fn(u); err != nil {
			return err
		}
		return kv.PutJSON(tx, bucketUsers, key(u.UserName), u)
	})
}

func (e *Engine) updateRole(name string, fn func(*Role) error) error {
	return e.store.Update(func(tx kv.Tx) error {
		r, err := loadRole(tx, name)
		if err != nil {
			return err
		}
		if err := fn(r); err != nil {
			return err
		}
		return kv.PutJSON(tx, bucketRoles, key(r.RoleName), r)
	})
}

// mutateHolder loads the user, group or role name, applies fn to its policies
// and saves it, keeping the policy usage index in step with the attached
// policies.
func (e *Engine) mutateHolder(tx kv.Tx, kind, name string, fn func(h *PolicyHolder) error) error {
	switch kind {
	case KindUser:
		u, err := loadUser(tx, name)
		if err != nil {
			return err
		}
		before := slices.Clone(u.AttachedPolicies)
		if err := fn(&u.PolicyHolder); err != nil {
			return err
		}
		if err := trackPolicyUse(tx, before, u.AttachedPolicies); err != nil {
			return err
		}
		return kv.PutJSON(tx, bucketUsers, key(u.UserName), u)
	case KindGroup:
		g, err := loadGroup(tx, name)
		if err != nil {
			return err
		}
		before := slices.Clone(g.AttachedPolicies)
		if err := fn(&g.PolicyHolder); err != nil {
			return err
		}
		if err := trackPolicyUse(tx, before, g.AttachedPolicies); err != nil {
			return err
		}
		return kv.PutJSON(tx, bucketGroups, key(g.GroupName), g)
	case KindRole:
		r, err := loadRole(tx, name)
		if err != nil {
			return err
		}
		before := slices.Clone(r.AttachedPolicies)
		if err := fn(&r.PolicyHolder); err != nil {
			return err
		}
		if err := trackPolicyUse(tx, before, r.AttachedPolicies); err != nil {
			return err
		}
		return kv.PutJSON(tx, bucketRoles, key(r.RoleName), r)
	}
	return errInvalidInput("unknown entity kind %q", kind)
}

// trackBoundaryUse applies the change of permissions boundary of one entity
// to the policy usage index.
func trackBoundaryUse(tx kv.Tx, before, after string) error {
	if before == after {
		return nil
	}
	for arn, d := range map[string]int{before: -1, after: 1} {
		if arn == "" {
			continue
		}
		var use policyUse
		if err := kv.GetJSON(tx, bucketPolicyUse, arn, &use); err != nil && !errors.Is(err, kv.ErrNotFound) {
			return err
		}
		use.Boundaries += d
		if use.Attached <= 0 && use.Boundaries <= 0 {
			if err := tx.Delete(bucketPolicyUse, arn); err != nil {
				return err
			}
			continue
		}
		if err := kv.PutJSON(tx, bucketPolicyUse, arn, &use); err != nil {
			return err
		}
	}
	return nil
}

// trackPolicyUse applies the change of attached policies of one entity to
// the policy usage index.
func trackPolicyUse(tx kv.Tx, before, after []string) error {
	delta := map[string]int{}
	for _, arn := range before {
		delta[arn]--
	}
	for _, arn := range after {
		delta[arn]++
	}
	for arn, d := range delta {
		if d == 0 {
			continue
		}
		var use policyUse
		if err := kv.GetJSON(tx, bucketPolicyUse, arn, &use); err != nil && !errors.Is(err, kv.ErrNotFound) {
			return err
		}
		use.Attached += d
		if use.Attached <= 0 && use.Boundaries <= 0 {
			if err := tx.Delete(bucketPolicyUse, arn); err != nil {
				return err
			}
			continue
		}
		if err := kv.PutJSON(tx, bucketPolicyUse, arn, &use); err != nil {
			return err
		}
	}
	return nil
}

func loadHolder(r kv.Reader, kind, name string) (*PolicyHolder, error) {
	switch kind {
	case KindUser:
		u, err := loadUser(r, name)
		if err != nil {
			return nil, err
		}
		return &u.PolicyHolder, nil
	case KindGroup:
		g, err := loadGroup(r, name)
		if err != nil {
			return nil, err
		}
		return &g.PolicyHolder, nil
	case KindRole:
		role, err := loadRole(r, name)
		if err != nil {
			return nil, err
		}
		return &role.PolicyHolder, nil
	}
	return nil, errInvalidInput("unknown entity kind %q", kind)
}
