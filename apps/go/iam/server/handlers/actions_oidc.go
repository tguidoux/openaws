package handlers

import (
	"github.com/tguidoux/openaws/pkgs/v1/iam"
)

// oidcProviderARN is the provider an OIDC action is authorized against.
func (h *Handler) oidcProviderARN(c *call) string {
	if arn := c.get("OpenIDConnectProviderArn"); arn != "" {
		return arn
	}
	return h.engine.OIDCProviderARN(c.get("Url"))
}

func registerOIDC(h *Handler) {
	provider := (*Handler).oidcProviderARN
	reg := func(name string, run func(*Handler, *call) (any, error)) {
		h.register("iam", name, provider, run)
	}
	reg("CreateOpenIDConnectProvider", func(h *Handler, c *call) (any, error) {
		if err := required(c, "Url"); err != nil {
			return nil, err
		}
		p, err := h.engine.CreateOpenIDConnectProvider(iam.CreateOIDCProviderInput{
			Url: c.get("Url"), ClientIDList: c.list("ClientIDList"), ThumbprintList: c.list("ThumbprintList"), Tags: c.tags("Tags"),
		})
		if err != nil {
			return nil, err
		}
		return struct {
			OpenIDConnectProviderArn string    `xml:"OpenIDConnectProviderArn"`
			Tags                     *[]xmlTag `xml:"Tags>member,omitempty"`
		}{p.Arn, tagsXML(p.Tags)}, nil
	})
	reg("GetOpenIDConnectProvider", func(h *Handler, c *call) (any, error) {
		if err := required(c, "OpenIDConnectProviderArn"); err != nil {
			return nil, err
		}
		p, err := h.engine.GetOpenIDConnectProvider(c.get("OpenIDConnectProviderArn"))
		if err != nil {
			return nil, err
		}
		return struct {
			Url            string    `xml:"Url"`
			ClientIDList   []string  `xml:"ClientIDList>member"`
			ThumbprintList []string  `xml:"ThumbprintList>member"`
			CreateDate     string    `xml:"CreateDate"`
			Tags           *[]xmlTag `xml:"Tags>member,omitempty"`
		}{p.Url, p.ClientIDList, p.ThumbprintList, isoTime(p.CreateDate), tagsXML(p.Tags)}, nil
	})
	h.register("iam", "ListOpenIDConnectProviders", star, func(h *Handler, c *call) (any, error) {
		list, err := h.engine.ListOpenIDConnectProviders()
		if err != nil {
			return nil, err
		}
		type entry struct {
			Arn string `xml:"Arn"`
		}
		out := make([]entry, len(list))
		for i, p := range list {
			out[i] = entry{p.Arn}
		}
		return struct {
			OpenIDConnectProviderList []entry `xml:"OpenIDConnectProviderList>member"`
		}{out}, nil
	})
	reg("DeleteOpenIDConnectProvider", func(h *Handler, c *call) (any, error) {
		if err := required(c, "OpenIDConnectProviderArn"); err != nil {
			return nil, err
		}
		return nil, h.engine.DeleteOpenIDConnectProvider(c.get("OpenIDConnectProviderArn"))
	})
	reg("AddClientIDToOpenIDConnectProvider", func(h *Handler, c *call) (any, error) {
		if err := required(c, "OpenIDConnectProviderArn", "ClientID"); err != nil {
			return nil, err
		}
		return nil, h.engine.AddClientIDToOpenIDConnectProvider(c.get("OpenIDConnectProviderArn"), c.get("ClientID"))
	})
	reg("RemoveClientIDFromOpenIDConnectProvider", func(h *Handler, c *call) (any, error) {
		if err := required(c, "OpenIDConnectProviderArn", "ClientID"); err != nil {
			return nil, err
		}
		return nil, h.engine.RemoveClientIDFromOpenIDConnectProvider(c.get("OpenIDConnectProviderArn"), c.get("ClientID"))
	})
	reg("UpdateOpenIDConnectProviderThumbprint", func(h *Handler, c *call) (any, error) {
		if err := required(c, "OpenIDConnectProviderArn"); err != nil {
			return nil, err
		}
		return nil, h.engine.UpdateOpenIDConnectProviderThumbprint(c.get("OpenIDConnectProviderArn"), c.list("ThumbprintList"))
	})
	reg("TagOpenIDConnectProvider", func(h *Handler, c *call) (any, error) {
		if err := required(c, "OpenIDConnectProviderArn"); err != nil {
			return nil, err
		}
		return nil, h.engine.TagOpenIDConnectProvider(c.get("OpenIDConnectProviderArn"), c.tags("Tags"))
	})
	reg("UntagOpenIDConnectProvider", func(h *Handler, c *call) (any, error) {
		if err := required(c, "OpenIDConnectProviderArn"); err != nil {
			return nil, err
		}
		return nil, h.engine.UntagOpenIDConnectProvider(c.get("OpenIDConnectProviderArn"), c.list("TagKeys"))
	})
	reg("ListOpenIDConnectProviderTags", func(h *Handler, c *call) (any, error) {
		if err := required(c, "OpenIDConnectProviderArn"); err != nil {
			return nil, err
		}
		p, err := h.engine.GetOpenIDConnectProvider(c.get("OpenIDConnectProviderArn"))
		if err != nil {
			return nil, err
		}
		return tagList(p.Tags), nil
	})
	// openaws extension: upload the provider's signing keys (JWKS) for
	// issuers OpenIAM cannot reach. An empty JWKS removes them.
	reg("PutOpenIDConnectProviderJWKS", func(h *Handler, c *call) (any, error) {
		if err := required(c, "OpenIDConnectProviderArn"); err != nil {
			return nil, err
		}
		return nil, h.engine.PutOpenIDConnectProviderJWKS(c.get("OpenIDConnectProviderArn"), c.get("JWKS"))
	})
}
