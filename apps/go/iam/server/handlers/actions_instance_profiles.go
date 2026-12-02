package handlers

import (
	"github.com/tguidoux/openaws/pkgs/v1/iam"
)

// instanceProfileARN returns the ARN of an existing instance profile (with
// its real path), or builds it from the request.
func (h *Handler) instanceProfileARN(c *call) string {
	name := c.get("InstanceProfileName")
	if p, err := h.engine.GetInstanceProfile(name); err == nil {
		return p.Arn
	}
	return h.engine.InstanceProfileARN(pathOr(c.get("Path")), name)
}

func instanceProfileList(profiles []*iam.InstanceProfile, marker string) any {
	out := make([]xmlInstanceProfile, len(profiles))
	for i, p := range profiles {
		out[i] = instanceProfileXML(p)
	}
	return struct {
		InstanceProfiles []xmlInstanceProfile `xml:"InstanceProfiles>member"`
		paging
	}{out, newPaging(marker)}
}

func registerInstanceProfiles(h *Handler, role func(*Handler, *call) string) {
	profile := (*Handler).instanceProfileARN
	reg := func(name string, resource func(*Handler, *call) string, run func(*Handler, *call) (any, error)) {
		h.register("iam", name, resource, run)
	}

	reg("CreateInstanceProfile", profile, func(h *Handler, c *call) (any, error) {
		if err := required(c, "InstanceProfileName"); err != nil {
			return nil, err
		}
		p, err := h.engine.CreateInstanceProfile(iam.CreateInstanceProfileInput{
			InstanceProfileName: c.get("InstanceProfileName"), Path: c.get("Path"), Tags: c.tags("Tags"),
		})
		if err != nil {
			return nil, err
		}
		return struct {
			InstanceProfile xmlInstanceProfile `xml:"InstanceProfile"`
		}{instanceProfileXML(p)}, nil
	})
	reg("GetInstanceProfile", profile, func(h *Handler, c *call) (any, error) {
		if err := required(c, "InstanceProfileName"); err != nil {
			return nil, err
		}
		p, err := h.engine.GetInstanceProfile(c.get("InstanceProfileName"))
		if err != nil {
			return nil, err
		}
		return struct {
			InstanceProfile xmlInstanceProfile `xml:"InstanceProfile"`
		}{instanceProfileXML(p)}, nil
	})
	reg("ListInstanceProfiles", star, func(h *Handler, c *call) (any, error) {
		p, err := c.page()
		if err != nil {
			return nil, err
		}
		profiles, marker, err := h.engine.ListInstanceProfiles(c.get("PathPrefix"), p)
		if err != nil {
			return nil, err
		}
		return instanceProfileList(profiles, marker), nil
	})
	reg("ListInstanceProfilesForRole", role, func(h *Handler, c *call) (any, error) {
		if err := required(c, "RoleName"); err != nil {
			return nil, err
		}
		p, err := c.page()
		if err != nil {
			return nil, err
		}
		profiles, marker, err := h.engine.ListInstanceProfilesForRole(c.get("RoleName"), p)
		if err != nil {
			return nil, err
		}
		return instanceProfileList(profiles, marker), nil
	})
	reg("DeleteInstanceProfile", profile, func(h *Handler, c *call) (any, error) {
		if err := required(c, "InstanceProfileName"); err != nil {
			return nil, err
		}
		return nil, h.engine.DeleteInstanceProfile(c.get("InstanceProfileName"))
	})
	reg("AddRoleToInstanceProfile", profile, func(h *Handler, c *call) (any, error) {
		if err := required(c, "InstanceProfileName", "RoleName"); err != nil {
			return nil, err
		}
		return nil, h.engine.AddRoleToInstanceProfile(c.get("InstanceProfileName"), c.get("RoleName"))
	})
	reg("RemoveRoleFromInstanceProfile", profile, func(h *Handler, c *call) (any, error) {
		if err := required(c, "InstanceProfileName", "RoleName"); err != nil {
			return nil, err
		}
		return nil, h.engine.RemoveRoleFromInstanceProfile(c.get("InstanceProfileName"), c.get("RoleName"))
	})
	reg("TagInstanceProfile", profile, func(h *Handler, c *call) (any, error) {
		if err := required(c, "InstanceProfileName"); err != nil {
			return nil, err
		}
		return nil, h.engine.TagInstanceProfile(c.get("InstanceProfileName"), c.tags("Tags"))
	})
	reg("UntagInstanceProfile", profile, func(h *Handler, c *call) (any, error) {
		if err := required(c, "InstanceProfileName"); err != nil {
			return nil, err
		}
		return nil, h.engine.UntagInstanceProfile(c.get("InstanceProfileName"), c.list("TagKeys"))
	})
	reg("ListInstanceProfileTags", profile, func(h *Handler, c *call) (any, error) {
		if err := required(c, "InstanceProfileName"); err != nil {
			return nil, err
		}
		p, err := h.engine.GetInstanceProfile(c.get("InstanceProfileName"))
		if err != nil {
			return nil, err
		}
		return tagList(p.Tags), nil
	})
}
