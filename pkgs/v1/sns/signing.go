package sns

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1" //nolint:gosec // SNS SignatureVersion 1 is SHA1withRSA.
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
)

// SigningCertPath is the API path serving the PEM certificate that verifies
// message signatures (SigningCertURL).
const SigningCertPath = "/opensns/v1/signing-cert.pem"

const signingKeySetting = "signing-key"

// signer signs HTTP/S, SQS and email-json envelopes like AWS SNS.
type signer struct {
	key     *rsa.PrivateKey
	certPEM []byte
}

type storedSigningKey struct {
	KeyPEM  string `json:"key"` // encrypted
	CertPEM string `json:"cert"`
}

// loadSigner loads the signing key from the store, creating it on first use.
func (e *Engine) loadSigner() (*signer, error) {
	var out *signer
	err := e.store.Update(func(tx kv.Tx) error {
		var stored storedSigningKey
		err := kv.GetJSON(tx, bucketSettings, signingKeySetting, &stored)
		if err == nil {
			keyPEM, err := e.decrypt(stored.KeyPEM)
			if err != nil {
				return err
			}
			block, _ := pem.Decode([]byte(keyPEM))
			if block == nil {
				return errors.New("sns: invalid stored signing key")
			}
			key, err := x509.ParsePKCS1PrivateKey(block.Bytes)
			if err != nil {
				return fmt.Errorf("sns: parsing signing key: %w", err)
			}
			out = &signer{key: key, certPEM: []byte(stored.CertPEM)}
			return nil
		}
		if !isNotFound(err) {
			return err
		}
		key, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			return err
		}
		tmpl := &x509.Certificate{
			SerialNumber: big.NewInt(time.Now().UnixNano()),
			Subject:      pkix.Name{CommonName: "sns.amazonaws.com", Organization: []string{"OpenSNS"}},
			NotBefore:    time.Now().Add(-time.Hour),
			NotAfter:     time.Now().AddDate(20, 0, 0),
			KeyUsage:     x509.KeyUsageDigitalSignature,
		}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
		if err != nil {
			return err
		}
		certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
		keyPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
		enc, err := e.encrypt(string(keyPEM))
		if err != nil {
			return err
		}
		out = &signer{key: key, certPEM: certPEM}
		return kv.PutJSON(tx, bucketSettings, signingKeySetting, storedSigningKey{KeyPEM: enc, CertPEM: string(certPEM)})
	})
	return out, err
}

// SigningCertificate returns the PEM certificate of the signing key.
func (e *Engine) SigningCertificate() []byte { return e.signer.certPEM }

// envelope is the JSON document SNS delivers to HTTP/S, SQS and email-json
// subscribers.
type envelope struct {
	Type              string                       `json:"Type"`
	MessageID         string                       `json:"MessageId"`
	Token             string                       `json:"Token,omitempty"`
	SequenceNumber    string                       `json:"SequenceNumber,omitempty"`
	TopicArn          string                       `json:"TopicArn"`
	Subject           string                       `json:"Subject,omitempty"`
	Message           string                       `json:"Message"`
	SubscribeURL      string                       `json:"SubscribeURL,omitempty"`
	Timestamp         string                       `json:"Timestamp"`
	SignatureVersion  string                       `json:"SignatureVersion"`
	Signature         string                       `json:"Signature"`
	SigningCertURL    string                       `json:"SigningCertURL"`
	UnsubscribeURL    string                       `json:"UnsubscribeURL,omitempty"`
	MessageAttributes map[string]envelopeAttribute `json:"MessageAttributes,omitempty"`
}

type envelopeAttribute struct {
	Type  string `json:"Type"`
	Value string `json:"Value"`
}

// stringToSign builds the canonical string SNS signs (the documented field
// order, which differs between notifications and confirmations).
func (env *envelope) stringToSign() string {
	var b strings.Builder
	add := func(k, v string) { b.WriteString(k + "\n" + v + "\n") }
	if env.Type == "Notification" {
		add("Message", env.Message)
		add("MessageId", env.MessageID)
		if env.SequenceNumber != "" {
			add("SequenceNumber", env.SequenceNumber)
		}
		if env.Subject != "" {
			add("Subject", env.Subject)
		}
		add("Timestamp", env.Timestamp)
		add("TopicArn", env.TopicArn)
		add("Type", env.Type)
		return b.String()
	}
	add("Message", env.Message)
	add("MessageId", env.MessageID)
	add("SubscribeURL", env.SubscribeURL)
	add("Timestamp", env.Timestamp)
	add("Token", env.Token)
	add("TopicArn", env.TopicArn)
	add("Type", env.Type)
	return b.String()
}

// sign fills Signature, SignatureVersion and SigningCertURL.
func (e *Engine) sign(env *envelope, version string) {
	if version != "2" {
		version = "1"
	}
	env.SignatureVersion = version
	env.SigningCertURL = e.opts.PublicURL + SigningCertPath
	var sig []byte
	var err error
	if version == "2" {
		h := sha256.Sum256([]byte(env.stringToSign()))
		sig, err = rsa.SignPKCS1v15(rand.Reader, e.signer.key, crypto.SHA256, h[:])
	} else {
		h := sha1.Sum([]byte(env.stringToSign())) //nolint:gosec // SignatureVersion 1.
		sig, err = rsa.SignPKCS1v15(rand.Reader, e.signer.key, crypto.SHA1, h[:])
	}
	if err != nil {
		e.logf("sns: signing message %s: %v", env.MessageID, err)
		return
	}
	env.Signature = base64.StdEncoding.EncodeToString(sig)
}

// VerifyEnvelope checks the signature of an SNS JSON envelope with this
// engine's signing certificate (used by tests and the SDK examples).
func (e *Engine) VerifyEnvelope(doc string) error {
	var env envelope
	if err := json.Unmarshal([]byte(doc), &env); err != nil {
		return err
	}
	sig, err := base64.StdEncoding.DecodeString(env.Signature)
	if err != nil {
		return err
	}
	if env.SignatureVersion == "2" {
		h := sha256.Sum256([]byte(env.stringToSign()))
		return rsa.VerifyPKCS1v15(&e.signer.key.PublicKey, crypto.SHA256, h[:], sig)
	}
	h := sha1.Sum([]byte(env.stringToSign())) //nolint:gosec // SignatureVersion 1.
	return rsa.VerifyPKCS1v15(&e.signer.key.PublicKey, crypto.SHA1, h[:], sig)
}
