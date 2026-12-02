// Package oidctest signs OpenID Connect tokens and serves JWKS documents for
// tests of AssumeRoleWithWebIdentity.
package oidctest

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"time"
)

// Key is a signing key with its key ID.
type Key struct {
	Kid string
	RSA *rsa.PrivateKey
	EC  *ecdsa.PrivateKey
}

// NewRSAKey generates a 2048-bit RS256 key.
func NewRSAKey(kid string) *Key {
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return &Key{Kid: kid, RSA: k}
}

// NewECKey generates a P-256 ES256 key.
func NewECKey(kid string) *Key {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		panic(err)
	}
	return &Key{Kid: kid, EC: k}
}

// Alg returns RS256 or ES256.
func (k *Key) Alg() string {
	if k.EC != nil {
		return "ES256"
	}
	return "RS256"
}

// JWK returns the public JWK of the key.
func (k *Key) JWK() map[string]string {
	if k.EC != nil {
		return map[string]string{"kty": "EC", "kid": k.Kid, "use": "sig", "alg": "ES256", "crv": "P-256",
			"x": b64(k.EC.X.FillBytes(make([]byte, 32))), "y": b64(k.EC.Y.FillBytes(make([]byte, 32)))}
	}
	return map[string]string{"kty": "RSA", "kid": k.Kid, "use": "sig", "alg": "RS256",
		"n": b64(k.RSA.N.Bytes()), "e": b64(big.NewInt(int64(k.RSA.E)).Bytes())}
}

// JWKS returns the JWKS document of keys.
func JWKS(keys ...*Key) string {
	list := make([]map[string]string, len(keys))
	for i, k := range keys {
		list[i] = k.JWK()
	}
	data, _ := json.Marshal(map[string]any{"keys": list})
	return string(data)
}

// Claims returns typical Kubernetes ServiceAccount token claims.
func Claims(issuer, namespace, serviceAccount, audience string, now time.Time) map[string]any {
	return map[string]any{
		"iss": issuer, "sub": "system:serviceaccount:" + namespace + ":" + serviceAccount, "aud": []string{audience},
		"iat": now.Unix(), "nbf": now.Unix(), "exp": now.Add(time.Hour).Unix(),
		"kubernetes.io": map[string]any{"namespace": namespace, "serviceaccount": map[string]string{"name": serviceAccount, "uid": "0000"}},
	}
}

// Sign returns a compact JWS of claims signed by k with its own algorithm.
func (k *Key) Sign(claims map[string]any) string {
	return k.SignWithHeader(map[string]any{"alg": k.Alg(), "kid": k.Kid, "typ": "JWT"}, claims)
}

// SignWithHeader signs claims with an explicit header (for negative tests).
func (k *Key) SignWithHeader(header, claims map[string]any) string {
	h, _ := json.Marshal(header)
	c, _ := json.Marshal(claims)
	input := b64(h) + "." + b64(c)
	digest := sha256.Sum256([]byte(input))
	var sig []byte
	var err error
	if k.EC != nil {
		var r, s *big.Int
		r, s, err = ecdsa.Sign(rand.Reader, k.EC, digest[:])
		sig = append(r.FillBytes(make([]byte, 32)), s.FillBytes(make([]byte, 32))...)
	} else {
		sig, err = rsa.SignPKCS1v15(rand.Reader, k.RSA, crypto.SHA256, digest[:])
	}
	if err != nil {
		panic(err)
	}
	return input + "." + b64(sig)
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }
