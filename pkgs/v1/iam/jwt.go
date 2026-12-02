package iam

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"strings"
	"time"
)

// Web identity token limits.
const (
	maxWebIdentityTokenSize = 16 << 10
	maxTokenLifetime        = 24 * time.Hour
	tokenClockSkew          = 60 * time.Second
)

func errInvalidIdentityToken(format string, args ...any) *Error {
	return newError(http.StatusBadRequest, "InvalidIdentityToken", format, args...)
}

func errExpiredWebIdentityToken() *Error {
	return newError(http.StatusBadRequest, "ExpiredTokenException", "Token expired: current date/time is after the token's exp claim")
}

func errIDPCommunication(format string, args ...any) *Error {
	return newError(http.StatusBadRequest, "IDPCommunicationError", format, args...)
}

// publicKey builds the key of a JWK (RSA >= 2048 bits or EC P-256 only).
func (k jwk) publicKey() (publicKey, error) {
	switch k.Kty {
	case "RSA":
		if k.Alg != "" && k.Alg != "RS256" {
			return publicKey{}, errors.New("RSA keys must use RS256")
		}
		n, err := b64Int(k.N)
		if err != nil {
			return publicKey{}, errors.New("invalid modulus")
		}
		e, err := b64Int(k.E)
		if err != nil || !e.IsInt64() || e.Int64() < 3 || e.Int64() > 1<<31-1 {
			return publicKey{}, errors.New("invalid exponent")
		}
		if n.BitLen() < 2048 {
			return publicKey{}, errors.New("RSA keys must be at least 2048 bits")
		}
		return publicKey{key: &rsa.PublicKey{N: n, E: int(e.Int64())}, alg: "RS256"}, nil
	case "EC":
		if k.Crv != "P-256" || (k.Alg != "" && k.Alg != "ES256") {
			return publicKey{}, errors.New("EC keys must be P-256 (ES256)")
		}
		x, errX := b64Int(k.X)
		y, errY := b64Int(k.Y)
		if errX != nil || errY != nil {
			return publicKey{}, errors.New("invalid EC point")
		}
		// Encode as an uncompressed point so the standard library validates
		// that it lies on the curve.
		point := make([]byte, 65)
		point[0] = 4
		if len(x.Bytes()) > 32 || len(y.Bytes()) > 32 {
			return publicKey{}, errors.New("invalid EC point")
		}
		x.FillBytes(point[1:33])
		y.FillBytes(point[33:])
		pub, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), point)
		if err != nil {
			return publicKey{}, errors.New("EC point is not on the P-256 curve")
		}
		return publicKey{key: pub, alg: "ES256"}, nil
	case "oct":
		return publicKey{}, errors.New("symmetric keys are not accepted")
	default:
		return publicKey{}, errors.New("unsupported key type " + k.Kty)
	}
}

func b64Int(s string) (*big.Int, error) {
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil || len(b) == 0 {
		return nil, errors.New("invalid base64url integer")
	}
	return new(big.Int).SetBytes(b), nil
}

// webIdentityClaims are the claims of a verified web identity token.
type webIdentityClaims struct {
	Issuer   string
	Subject  string
	Audience []string
	AMR      []string
	Expiry   time.Time
	IssuedAt time.Time
	// Kubernetes holds the kubernetes.io claim of ServiceAccount tokens.
	Namespace      string
	ServiceAccount string
}

type jwtHeader struct {
	Alg  string `json:"alg"`
	Kid  string `json:"kid"`
	Typ  string `json:"typ"`
	Crit any    `json:"crit"`
}

type rawClaims struct {
	Iss        string          `json:"iss"`
	Sub        string          `json:"sub"`
	Aud        json.RawMessage `json:"aud"`
	AMR        json.RawMessage `json:"amr"`
	Exp        *json.Number    `json:"exp"`
	Nbf        *json.Number    `json:"nbf"`
	Iat        *json.Number    `json:"iat"`
	Kubernetes *struct {
		Namespace      string `json:"namespace"`
		ServiceAccount *struct {
			Name string `json:"name"`
		} `json:"serviceaccount"`
	} `json:"kubernetes.io"`
}

// parsedToken is a structurally valid, not yet verified, compact JWS.
type parsedToken struct {
	header       jwtHeader
	claims       rawClaims
	signingInput string
	signature    []byte
}

// parseWebIdentityToken decodes a compact JWS without verifying it.
func parseWebIdentityToken(token string) (*parsedToken, error) {
	if len(token) > maxWebIdentityTokenSize {
		return nil, errInvalidIdentityToken("The web identity token is too large")
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, errInvalidIdentityToken("The web identity token is not a valid JWT")
	}
	var t parsedToken
	if err := decodeSegment(parts[0], &t.header); err != nil {
		return nil, errInvalidIdentityToken("The web identity token header is invalid")
	}
	if err := decodeSegment(parts[1], &t.claims); err != nil {
		return nil, errInvalidIdentityToken("The web identity token claims are invalid")
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(sig) == 0 {
		return nil, errInvalidIdentityToken("The web identity token signature is invalid")
	}
	if t.header.Crit != nil {
		return nil, errInvalidIdentityToken("The web identity token uses unsupported critical header parameters")
	}
	switch t.header.Alg {
	case "RS256", "ES256":
	default:
		return nil, errInvalidIdentityToken("Unsupported web identity token signing algorithm %q", t.header.Alg)
	}
	if t.header.Kid == "" {
		return nil, errInvalidIdentityToken("The web identity token header has no kid")
	}
	t.signingInput = parts[0] + "." + parts[1]
	t.signature = sig
	return &t, nil
}

func decodeSegment(seg string, out any) error {
	data, err := base64.RawURLEncoding.DecodeString(seg)
	if err != nil {
		return err
	}
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.UseNumber()
	return dec.Decode(out)
}

// verifySignature checks the JWS signature with key (alg must match the key).
func (t *parsedToken) verifySignature(key publicKey) error {
	if key.alg != t.header.Alg {
		return errInvalidIdentityToken("The web identity token algorithm %s does not match the key", t.header.Alg)
	}
	digest := sha256.Sum256([]byte(t.signingInput))
	switch pub := key.key.(type) {
	case *rsa.PublicKey:
		if rsa.VerifyPKCS1v15(pub, crypto.SHA256, digest[:], t.signature) == nil {
			return nil
		}
	case *ecdsa.PublicKey:
		// JWS ES256 signatures are the raw 32-byte R || S.
		if len(t.signature) == 64 {
			r := new(big.Int).SetBytes(t.signature[:32])
			s := new(big.Int).SetBytes(t.signature[32:])
			if ecdsa.Verify(pub, digest[:], r, s) {
				return nil
			}
		}
	}
	return errInvalidIdentityToken("The web identity token signature is invalid")
}

// validateClaims checks iss, aud, exp, nbf and iat of a token signed by p.
func (t *parsedToken) validateClaims(p *OIDCProvider, now time.Time) (*webIdentityClaims, error) {
	c := t.claims
	if c.Iss != p.Issuer() {
		return nil, errInvalidIdentityToken("Issuer mismatch")
	}
	aud, err := stringOrList(c.Aud)
	if err != nil || len(aud) == 0 {
		return nil, errInvalidIdentityToken("The web identity token has no valid aud claim")
	}
	match := false
	for _, a := range aud {
		if containsString(p.ClientIDList, a) {
			match = true
			break
		}
	}
	if !match {
		return nil, errInvalidIdentityToken("Incorrect token audience")
	}
	if c.Sub == "" {
		return nil, errInvalidIdentityToken("The web identity token has no sub claim")
	}
	exp, err := numericDate(c.Exp)
	if err != nil || c.Exp == nil {
		return nil, errInvalidIdentityToken("The web identity token has no valid exp claim")
	}
	if !now.Before(exp.Add(tokenClockSkew)) {
		return nil, errExpiredWebIdentityToken()
	}
	if c.Nbf != nil {
		nbf, err := numericDate(c.Nbf)
		if err != nil || nbf.After(now.Add(tokenClockSkew)) {
			return nil, errInvalidIdentityToken("The web identity token is not valid yet (nbf)")
		}
	}
	var iat time.Time
	if c.Iat != nil {
		if iat, err = numericDate(c.Iat); err != nil || iat.After(now.Add(tokenClockSkew)) {
			return nil, errInvalidIdentityToken("The web identity token was issued in the future (iat)")
		}
		if exp.Sub(iat) > maxTokenLifetime {
			return nil, errInvalidIdentityToken("The web identity token lifetime exceeds 24 hours")
		}
	} else if exp.Sub(now) > maxTokenLifetime {
		return nil, errInvalidIdentityToken("The web identity token lifetime exceeds 24 hours")
	}
	amr, _ := stringOrList(c.AMR)
	out := &webIdentityClaims{Issuer: c.Iss, Subject: c.Sub, Audience: aud, AMR: amr, Expiry: exp, IssuedAt: iat}
	if k := c.Kubernetes; k != nil {
		out.Namespace = k.Namespace
		if k.ServiceAccount != nil {
			out.ServiceAccount = k.ServiceAccount.Name
		}
	}
	return out, nil
}

func stringOrList(raw json.RawMessage) ([]string, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return []string{s}, nil
	}
	var list []string
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, err
	}
	return list, nil
}

func numericDate(n *json.Number) (time.Time, error) {
	if n == nil {
		return time.Time{}, nil
	}
	f, err := n.Float64()
	if err != nil || f < 0 || f > 1<<40 {
		return time.Time{}, errors.New("invalid NumericDate")
	}
	return time.Unix(int64(f), 0).UTC(), nil
}

func containsString(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}
