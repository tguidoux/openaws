package ui

import (
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/tguidoux/openaws/pkgs/v1/iam"
)

func oidcPath(arn string) string { return "/identity-provider?arn=" + url.QueryEscape(arn) }

func (h *handler) identityProviders(w http.ResponseWriter, r *http.Request) {
	list, err := h.engine.ListOpenIDConnectProviders()
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.render(w, "identity_providers.html", page(r, "Identity providers", "idp"), map[string]any{"Providers": list})
}

func (h *handler) createIdentityProvider(w http.ResponseWriter, r *http.Request) {
	clientIDs := splitList(r.FormValue("audiences"))
	if len(clientIDs) == 0 {
		clientIDs = []string{"sts.amazonaws.com"}
	}
	p, err := h.engine.CreateOpenIDConnectProvider(iam.CreateOIDCProviderInput{
		Url: strings.TrimSpace(r.FormValue("url")), ClientIDList: clientIDs, ThumbprintList: splitList(r.FormValue("thumbprints")),
	})
	if err != nil {
		redirect(w, r, "/identity-providers", "", err)
		return
	}
	if jwks := strings.TrimSpace(r.FormValue("jwks")); jwks != "" {
		if err := h.engine.PutOpenIDConnectProviderJWKS(p.Arn, jwks); err != nil {
			redirect(w, r, oidcPath(p.Arn), "", err)
			return
		}
	}
	redirect(w, r, oidcPath(p.Arn), "Identity provider created", nil)
}

func (h *handler) identityProvider(w http.ResponseWriter, r *http.Request) {
	p, err := h.engine.GetOpenIDConnectProvider(r.URL.Query().Get("arn"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	audience := "sts.amazonaws.com"
	if len(p.ClientIDList) > 0 {
		audience = p.ClientIDList[0]
	}
	trust := `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Federated":"` + p.Arn + `"},` +
		`"Action":"sts:AssumeRoleWithWebIdentity","Condition":{"StringEquals":{` +
		`"` + p.Url + `:sub":"system:serviceaccount:NAMESPACE:SERVICE_ACCOUNT","` + p.Url + `:aud":"` + audience + `"}}}]}`
	h.render(w, "identity_provider.html", page(r, p.Url, "idp"), map[string]any{
		"Provider": p, "JWKS": prettyJSON(p.JWKS), "Trust": prettyJSON(trust), "Endpoint": h.endpoint, "Audience": audience,
	})
}

func (h *handler) deleteIdentityProvider(w http.ResponseWriter, r *http.Request) {
	arn := r.FormValue("arn")
	if err := h.engine.DeleteOpenIDConnectProvider(arn); err != nil {
		redirect(w, r, oidcPath(arn), "", err)
		return
	}
	redirect(w, r, "/identity-providers", "Identity provider deleted", nil)
}

func (h *handler) updateIdentityProvider(w http.ResponseWriter, r *http.Request) {
	arn := r.FormValue("arn")
	p, err := h.engine.GetOpenIDConnectProvider(arn)
	if err != nil {
		redirect(w, r, oidcPath(arn), "", err)
		return
	}
	want := splitList(r.FormValue("audiences"))
	for _, id := range p.ClientIDList {
		if !slices.Contains(want, id) {
			if err := h.engine.RemoveClientIDFromOpenIDConnectProvider(arn, id); err != nil {
				redirect(w, r, oidcPath(arn), "", err)
				return
			}
		}
	}
	for _, id := range want {
		if !slices.Contains(p.ClientIDList, id) {
			if err := h.engine.AddClientIDToOpenIDConnectProvider(arn, id); err != nil {
				redirect(w, r, oidcPath(arn), "", err)
				return
			}
		}
	}
	err = h.engine.UpdateOpenIDConnectProviderThumbprint(arn, splitList(r.FormValue("thumbprints")))
	redirect(w, r, oidcPath(arn), "Identity provider updated", err)
}

func (h *handler) putIdentityProviderJWKS(w http.ResponseWriter, r *http.Request) {
	arn := r.FormValue("arn")
	jwks := strings.TrimSpace(r.FormValue("jwks"))
	msg := "Signing keys uploaded"
	if jwks == "" {
		msg = "Uploaded keys removed: keys are fetched from the issuer"
	}
	redirect(w, r, oidcPath(arn), msg, h.engine.PutOpenIDConnectProviderJWKS(arn, jwks))
}
