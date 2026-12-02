package iam

import (
	"context"
	"crypto"
	"crypto/sha1" //nolint:gosec // IAM OIDC thumbprints are SHA-1 by definition.
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
)

const bucketOIDC = "iam_oidc_providers"

// OIDC provider limits (AWS IAM quotas) and key fetching settings.
const (
	MaxClientIDsPerOIDCProvider   = 100
	MaxThumbprintsPerOIDCProvider = 5
	MaxJWKSKeys                   = 10
	maxJWKSDocumentSize           = 1 << 20
	jwksCacheTTL                  = 15 * time.Minute
	jwksStaleTTL                  = 24 * time.Hour
	jwksRefetchInterval           = time.Minute
	oidcFetchTimeout              = 10 * time.Second
)

// OIDCProvider is an IAM OpenID Connect identity provider. Url is the issuer
// without the https:// scheme (host and optional path), as AWS stores it.
type OIDCProvider struct {
	Url            string    `json:"Url"`
	Arn            string    `json:"Arn"`
	ClientIDList   []string  `json:"ClientIDList"`
	ThumbprintList []string  `json:"ThumbprintList"`
	CreateDate     time.Time `json:"CreateDate"`
	Tags           []Tag     `json:"Tags,omitempty"`
	// JWKS is an uploaded JSON Web Key Set (openaws extension,
	// PutOpenIDConnectProviderJWKS). When set it is used instead of fetching
	// the issuer's discovery document, for issuers OpenIAM cannot reach.
	JWKS          string     `json:"JWKS,omitempty"`
	JWKSUpdatedAt *time.Time `json:"JWKSUpdatedAt,omitempty"`
}

// Issuer returns the iss claim value of tokens issued by the provider.
func (p *OIDCProvider) Issuer() string { return "https://" + p.Url }

// CreateOIDCProviderInput is the input of CreateOpenIDConnectProvider.
type CreateOIDCProviderInput struct {
	Url            string
	ClientIDList   []string
	ThumbprintList []string
	Tags           []Tag
}

// OIDCProviderARN returns the ARN of the provider for an issuer URL (with or
// without the https:// scheme).
func (e *Engine) OIDCProviderARN(issuerURL string) string {
	return e.arn("oidc-provider/", "", strings.TrimPrefix(issuerURL, "https://"))
}

// normalizeOIDCURL validates an issuer URL and returns it without the
// scheme and the trailing slash.
func normalizeOIDCURL(raw string) (string, error) {
	if len(raw) > 255 || !strings.HasPrefix(raw, "https://") {
		return "", errValidation("The URL must begin with https:// and be at most 255 characters")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return "", errValidation("The URL %q is not a valid OpenID Connect issuer URL", raw)
	}
	return strings.TrimSuffix(strings.TrimPrefix(raw, "https://"), "/"), nil
}

func validateClientIDs(ids []string) error {
	if len(ids) > MaxClientIDsPerOIDCProvider {
		return errLimitExceeded("Cannot exceed quota for ClientIdsPerOpenIdConnectProvider: %d", MaxClientIDsPerOIDCProvider)
	}
	for _, id := range ids {
		if id == "" || len(id) > 255 {
			return errValidation("Client IDs must be 1-255 characters")
		}
	}
	return nil
}

func normalizeThumbprints(list []string) ([]string, error) {
	if len(list) > MaxThumbprintsPerOIDCProvider {
		return nil, errLimitExceeded("Cannot exceed quota for ThumbprintsPerOpenIdConnectProvider: %d", MaxThumbprintsPerOIDCProvider)
	}
	out := make([]string, 0, len(list))
	for _, t := range list {
		if _, err := hex.DecodeString(t); err != nil || len(t) != 40 {
			return nil, errValidation("Thumbprints must be 40 hexadecimal characters (SHA-1)")
		}
		out = append(out, strings.ToLower(t))
	}
	return out, nil
}

func dedupe(list []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, v := range list {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

// CreateOpenIDConnectProvider registers an OIDC identity provider.
func (e *Engine) CreateOpenIDConnectProvider(in CreateOIDCProviderInput) (*OIDCProvider, error) {
	u, err := normalizeOIDCURL(in.Url)
	if err != nil {
		return nil, err
	}
	if err := validateClientIDs(in.ClientIDList); err != nil {
		return nil, err
	}
	thumbprints, err := normalizeThumbprints(in.ThumbprintList)
	if err != nil {
		return nil, err
	}
	tags, err := mergeTags(nil, in.Tags)
	if err != nil {
		return nil, err
	}
	p := &OIDCProvider{
		Url: u, Arn: e.OIDCProviderARN(u), ClientIDList: dedupe(in.ClientIDList), ThumbprintList: dedupe(thumbprints),
		CreateDate: e.now(), Tags: tags,
	}
	return p, e.store.Update(func(tx kv.Tx) error {
		if _, err := tx.Get(bucketOIDC, u); err == nil {
			return errAlreadyExists("Provider with url https://%s already exists.", u)
		}
		return kv.PutJSON(tx, bucketOIDC, u, p)
	})
}

// oidcKey returns the storage key of a provider ARN.
func (e *Engine) oidcKey(arn string) (string, error) {
	prefix := e.arn("oidc-provider/", "", "")
	if !strings.HasPrefix(arn, prefix) || len(arn) == len(prefix) {
		return "", errInvalidInput("Invalid OpenID Connect provider ARN: %s", arn)
	}
	return arn[len(prefix):], nil
}

func (e *Engine) loadOIDCProvider(r kv.Reader, arn string) (*OIDCProvider, error) {
	k, err := e.oidcKey(arn)
	if err != nil {
		return nil, err
	}
	p, err := getJSON[OIDCProvider](r, bucketOIDC, k)
	if isNotFound(err) {
		return nil, errNoSuchEntity("OpenIDConnect Provider not found for arn %s", arn)
	}
	return p, err
}

// GetOpenIDConnectProvider returns a provider by ARN.
func (e *Engine) GetOpenIDConnectProvider(arn string) (*OIDCProvider, error) {
	var p *OIDCProvider
	err := e.store.View(func(r kv.Reader) (err error) {
		p, err = e.loadOIDCProvider(r, arn)
		return err
	})
	return p, err
}

// ListOpenIDConnectProviders returns every provider, sorted by ARN.
func (e *Engine) ListOpenIDConnectProviders() ([]*OIDCProvider, error) {
	var out []*OIDCProvider
	err := e.store.View(func(r kv.Reader) (err error) {
		out, err = kv.ListJSON[*OIDCProvider](r, bucketOIDC, "")
		return err
	})
	sort.Slice(out, func(i, j int) bool { return out[i].Arn < out[j].Arn })
	return out, err
}

// DeleteOpenIDConnectProvider removes a provider.
func (e *Engine) DeleteOpenIDConnectProvider(arn string) error {
	err := e.store.Update(func(tx kv.Tx) error {
		p, err := e.loadOIDCProvider(tx, arn)
		if err != nil {
			return err
		}
		return tx.Delete(bucketOIDC, p.Url)
	})
	if err == nil {
		e.jwks.forget(arn)
	}
	return err
}

func (e *Engine) updateOIDCProvider(arn string, fn func(p *OIDCProvider) error) error {
	err := e.store.Update(func(tx kv.Tx) error {
		p, err := e.loadOIDCProvider(tx, arn)
		if err != nil {
			return err
		}
		if err := fn(p); err != nil {
			return err
		}
		return kv.PutJSON(tx, bucketOIDC, p.Url, p)
	})
	if err == nil {
		e.jwks.forget(arn)
	}
	return err
}

// AddClientIDToOpenIDConnectProvider adds an audience to a provider.
func (e *Engine) AddClientIDToOpenIDConnectProvider(arn, clientID string) error {
	if err := validateClientIDs([]string{clientID}); err != nil {
		return err
	}
	return e.updateOIDCProvider(arn, func(p *OIDCProvider) error {
		p.ClientIDList = dedupe(append(p.ClientIDList, clientID))
		return validateClientIDs(p.ClientIDList)
	})
}

// RemoveClientIDFromOpenIDConnectProvider removes an audience (removing a
// missing one is not an error, as on AWS).
func (e *Engine) RemoveClientIDFromOpenIDConnectProvider(arn, clientID string) error {
	return e.updateOIDCProvider(arn, func(p *OIDCProvider) error {
		out := []string{}
		for _, id := range p.ClientIDList {
			if id != clientID {
				out = append(out, id)
			}
		}
		p.ClientIDList = out
		return nil
	})
}

// UpdateOpenIDConnectProviderThumbprint replaces the thumbprint list.
func (e *Engine) UpdateOpenIDConnectProviderThumbprint(arn string, thumbprints []string) error {
	list, err := normalizeThumbprints(thumbprints)
	if err != nil {
		return err
	}
	return e.updateOIDCProvider(arn, func(p *OIDCProvider) error {
		p.ThumbprintList = dedupe(list)
		return nil
	})
}

// TagOpenIDConnectProvider adds or replaces tags.
func (e *Engine) TagOpenIDConnectProvider(arn string, tags []Tag) error {
	return e.updateOIDCProvider(arn, func(p *OIDCProvider) (err error) {
		p.Tags, err = mergeTags(p.Tags, tags)
		return err
	})
}

// UntagOpenIDConnectProvider removes tags.
func (e *Engine) UntagOpenIDConnectProvider(arn string, keys []string) error {
	return e.updateOIDCProvider(arn, func(p *OIDCProvider) error {
		p.Tags = removeTags(p.Tags, keys)
		return nil
	})
}

// PutOpenIDConnectProviderJWKS uploads the signing keys of a provider
// (openaws extension). An empty document removes them, so the keys are
// fetched from the issuer's discovery document again.
func (e *Engine) PutOpenIDConnectProviderJWKS(arn, jwks string) error {
	if jwks != "" {
		if _, err := parseJWKS([]byte(jwks)); err != nil {
			return err
		}
	}
	return e.updateOIDCProvider(arn, func(p *OIDCProvider) error {
		p.JWKS = jwks
		p.JWKSUpdatedAt = nil
		if jwks != "" {
			now := e.now()
			p.JWKSUpdatedAt = &now
		}
		return nil
	})
}

// providerForIssuer returns the provider whose issuer is iss.
func (e *Engine) providerForIssuer(iss string) (*OIDCProvider, error) {
	if !strings.HasPrefix(iss, "https://") {
		return nil, errInvalidIdentityToken("No OpenIDConnect provider found in your account for %s", iss)
	}
	var p *OIDCProvider
	err := e.store.View(func(r kv.Reader) (err error) {
		p, err = getJSON[OIDCProvider](r, bucketOIDC, strings.TrimPrefix(iss, "https://"))
		return err
	})
	if isNotFound(err) {
		return nil, errInvalidIdentityToken("No OpenIDConnect provider found in your account for %s", iss)
	}
	return p, err
}

// ---------------------------------------------------------------------------
// JSON Web Key Sets
// ---------------------------------------------------------------------------

type jwk struct {
	Kty string `json:"kty"`
	Kid string `json:"kid"`
	Use string `json:"use"`
	Alg string `json:"alg"`
	N   string `json:"n"`
	E   string `json:"e"`
	Crv string `json:"crv"`
	X   string `json:"x"`
	Y   string `json:"y"`
}

// publicKey is a verified signing key of a JWKS.
type publicKey struct {
	key crypto.PublicKey
	alg string // RS256 or ES256
}

// parseJWKS validates a JWKS document: 1-10 keys with a kid, RSA keys of at
// least 2048 bits or P-256 EC keys; symmetric and unknown keys are refused.
func parseJWKS(data []byte) (map[string]publicKey, error) {
	if len(data) > maxJWKSDocumentSize {
		return nil, errInvalidInput("The JWKS document must be at most 1 MiB")
	}
	var doc struct {
		Keys []jwk `json:"keys"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, errInvalidInput("The JWKS document is not valid JSON: %v", err)
	}
	if len(doc.Keys) == 0 || len(doc.Keys) > MaxJWKSKeys {
		return nil, errInvalidInput("The JWKS document must contain 1-%d keys", MaxJWKSKeys)
	}
	keys := map[string]publicKey{}
	for i, k := range doc.Keys {
		if k.Kid == "" {
			return nil, errInvalidInput("JWKS key %d has no kid", i)
		}
		if k.Use != "" && k.Use != "sig" {
			continue
		}
		pk, err := k.publicKey()
		if err != nil {
			return nil, errInvalidInput("JWKS key %q: %v", k.Kid, err)
		}
		if _, dup := keys[k.Kid]; dup {
			return nil, errInvalidInput("JWKS key id %q is duplicated", k.Kid)
		}
		keys[k.Kid] = pk
	}
	if len(keys) == 0 {
		return nil, errInvalidInput("The JWKS document has no signing key")
	}
	return keys, nil
}

// ---------------------------------------------------------------------------
// Key retrieval: uploaded JWKS or OIDC discovery (cached)
// ---------------------------------------------------------------------------

type jwksEntry struct {
	keys      map[string]publicKey
	fetchedAt time.Time
	triedAt   time.Time
}

type jwksCache struct {
	mu      sync.Mutex
	entries map[string]*jwksEntry
}

func (c *jwksCache) forget(arn string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.entries, arn)
}

// signingKey returns the key kid of a provider: from its uploaded JWKS, or
// from the issuer's discovery document like AWS (cached for 15 minutes,
// refetched at most once a minute when the kid is unknown).
func (e *Engine) signingKey(ctx context.Context, p *OIDCProvider, kid string) (publicKey, error) {
	if p.JWKS != "" {
		keys, err := parseJWKS([]byte(p.JWKS))
		if err != nil {
			return publicKey{}, err
		}
		if k, ok := keys[kid]; ok {
			return k, nil
		}
		return publicKey{}, errInvalidIdentityToken("No matching key found in the provider's uploaded JWKS for kid %q", kid)
	}

	c := &e.jwks
	c.mu.Lock()
	defer c.mu.Unlock()
	now := e.opts.Now()
	entry := c.entries[p.Arn]
	if entry != nil && now.Sub(entry.fetchedAt) < jwksCacheTTL {
		if k, ok := entry.keys[kid]; ok {
			return k, nil
		}
	}
	if entry == nil || now.Sub(entry.triedAt) >= jwksRefetchInterval {
		keys, err := e.fetchJWKS(ctx, p)
		if entry == nil {
			entry = &jwksEntry{}
			c.entries[p.Arn] = entry
		}
		entry.triedAt = now
		if err == nil {
			entry.keys, entry.fetchedAt = keys, now
		} else if entry.keys == nil || now.Sub(entry.fetchedAt) >= jwksStaleTTL {
			return publicKey{}, err
		}
	}
	if k, ok := entry.keys[kid]; ok && now.Sub(entry.fetchedAt) < jwksStaleTTL {
		return k, nil
	}
	return publicKey{}, errInvalidIdentityToken("No matching key found in the provider's JWKS for kid %q", kid)
}

// fetchJWKS reads {issuer}/.well-known/openid-configuration and its jwks_uri.
func (e *Engine) fetchJWKS(ctx context.Context, p *OIDCProvider) (map[string]publicKey, error) {
	client := e.oidcHTTPClient(p.ThumbprintList)
	var discovery struct {
		Issuer  string `json:"issuer"`
		JWKSURI string `json:"jwks_uri"`
	}
	data, err := fetchHTTPS(ctx, client, p.Issuer()+"/.well-known/openid-configuration")
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &discovery); err != nil {
		return nil, errIDPCommunication("The OpenID Connect discovery document of %s is not valid JSON", p.Issuer())
	}
	if strings.TrimSuffix(discovery.Issuer, "/") != p.Issuer() {
		return nil, errIDPCommunication("The discovery document issuer %q does not match %s", discovery.Issuer, p.Issuer())
	}
	if data, err = fetchHTTPS(ctx, client, discovery.JWKSURI); err != nil {
		return nil, err
	}
	keys, err := parseJWKS(data)
	if err != nil {
		return nil, errIDPCommunication("The JWKS of %s is invalid: %s", p.Issuer(), AsError(err).Message)
	}
	return keys, nil
}

func fetchHTTPS(ctx context.Context, client *http.Client, rawURL string) ([]byte, error) {
	if !strings.HasPrefix(rawURL, "https://") {
		return nil, errIDPCommunication("OpenID Connect endpoints must use https: %q", rawURL)
	}
	ctx, cancel := context.WithTimeout(ctx, oidcFetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, errIDPCommunication("Invalid OpenID Connect URL %q", rawURL)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, errIDPCommunication("Couldn't retrieve verification key from your identity provider: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errIDPCommunication("Couldn't retrieve verification key from your identity provider: %s returned HTTP %d", rawURL, resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxJWKSDocumentSize+1))
	if err != nil {
		return nil, errIDPCommunication("Couldn't retrieve verification key from your identity provider: %v", err)
	}
	if len(data) > maxJWKSDocumentSize {
		return nil, errIDPCommunication("The response of %s exceeds 1 MiB", rawURL)
	}
	return data, nil
}

// oidcHTTPClient returns a client that trusts the issuer's certificate when
// it chains to the trusted roots or, as on AWS, when a certificate of the
// presented chain has one of the provider's SHA-1 thumbprints (self-signed
// or private CA issuers). The host name is always verified.
func (e *Engine) oidcHTTPClient(thumbprints []string) *http.Client {
	roots := e.opts.OIDCRootCAs
	dialer := &net.Dialer{Timeout: oidcFetchTimeout}
	transport := &http.Transport{
		TLSHandshakeTimeout: oidcFetchTimeout,
		// The TLS connection is built here so the verification knows the
		// host name it must match (also for IP address issuers).
		DialTLSContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, _, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			raw, err := dialer.DialContext(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			conn := tls.Client(raw, &tls.Config{
				MinVersion:         tls.VersionTLS12,
				ServerName:         host,
				InsecureSkipVerify: true, //nolint:gosec // verified in VerifyConnection below.
				VerifyConnection: func(cs tls.ConnectionState) error {
					return verifyIssuerCertificate(cs.PeerCertificates, host, roots, thumbprints)
				},
			})
			if err := conn.HandshakeContext(ctx); err != nil {
				_ = raw.Close()
				return nil, err
			}
			return conn, nil
		},
	}
	return &http.Client{
		Timeout:   oidcFetchTimeout,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if req.URL.Scheme != "https" || len(via) >= 3 {
				return errors.New("redirects must stay on https (at most 3)")
			}
			return nil
		},
	}
}

func verifyIssuerCertificate(chain []*x509.Certificate, host string, roots *x509.CertPool, thumbprints []string) error {
	if len(chain) == 0 {
		return errors.New("no server certificate")
	}
	leaf := chain[0]
	intermediates := x509.NewCertPool()
	for _, c := range chain[1:] {
		intermediates.AddCert(c)
	}
	opts := x509.VerifyOptions{DNSName: host, Roots: roots, Intermediates: intermediates}
	_, verifyErr := leaf.Verify(opts)
	if verifyErr == nil {
		return nil
	}
	pinned := x509.NewCertPool()
	found := false
	for _, c := range chain {
		sum := sha1.Sum(c.Raw) //nolint:gosec // AWS thumbprint format.
		for _, t := range thumbprints {
			if hex.EncodeToString(sum[:]) == t {
				pinned.AddCert(c)
				found = true
			}
		}
	}
	if !found {
		return fmt.Errorf("untrusted certificate and no matching thumbprint: %w", verifyErr)
	}
	opts.Roots = pinned
	if _, err := leaf.Verify(opts); err != nil {
		return fmt.Errorf("certificate matching the thumbprint does not verify the server: %w", err)
	}
	return nil
}
