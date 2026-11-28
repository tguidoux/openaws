package main

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// pbkdf2Iterations follows the OWASP recommendation for PBKDF2-HMAC-SHA256.
const pbkdf2Iterations = 600_000

// hashPassword returns "pbkdf2-sha256$<iterations>$<salt hex>$<key hex>".
func hashPassword(password string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key, err := pbkdf2.Key(sha256.New, password, salt, pbkdf2Iterations, 32)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("pbkdf2-sha256$%d$%x$%x", pbkdf2Iterations, salt, key), nil
}

// verifyPassword checks password against a hashPassword result.
func verifyPassword(encoded, password string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 4 || parts[0] != "pbkdf2-sha256" {
		return false
	}
	iter, err := strconv.Atoi(parts[1])
	if err != nil || iter < 1 {
		return false
	}
	salt, err1 := hex.DecodeString(parts[2])
	want, err2 := hex.DecodeString(parts[3])
	if err1 != nil || err2 != nil {
		return false
	}
	got, err := pbkdf2.Key(sha256.New, password, salt, iter, len(want))
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare(got, want) == 1
}

// settings are the console customizations chosen during onboarding.
type settings struct {
	// DisplayName replaces "openaws" in the console header.
	DisplayName string `json:"displayName"`
	// Region and AccountID are the defaults for credentials created by the
	// console.
	Region    string `json:"region"`
	AccountID string `json:"accountId"`
}

// persisted is the console state saved to disk.
type persisted struct {
	Onboarded    bool      `json:"onboarded"`
	OnboardedAt  time.Time `json:"onboardedAt,omitempty"`
	PasswordHash string    `json:"passwordHash,omitempty"`
	Settings     settings  `json:"settings"`
	// SharedKey is the access key ID created during onboarding (the secret is
	// never stored by the console).
	SharedKey string `json:"sharedKey,omitempty"`
}

// stateStore keeps the onboarding state in a JSON file (or in memory when
// path is empty) and the login sessions in memory.
type stateStore struct {
	mu       sync.RWMutex
	path     string
	data     persisted
	sessions map[string]time.Time // sha256(session token) -> expiry
	ttl      time.Duration
}

var errAlreadyOnboarded = errors.New("console is already onboarded")

func loadState(path string, defaults settings) (*stateStore, error) {
	s := &stateStore{path: path, sessions: map[string]time.Time{}, ttl: 12 * time.Hour}
	s.data.Settings = defaults
	if path == "" {
		return s, nil
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading console state %s: %w", path, err)
	}
	if err := json.Unmarshal(b, &s.data); err != nil {
		return nil, fmt.Errorf("parsing console state %s: %w", path, err)
	}
	return s, nil
}

func (s *stateStore) snapshot() persisted {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.data
}

// onboard completes onboarding. password may be empty when login is disabled.
func (s *stateStore) onboard(password string, st settings, sharedKey string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data.Onboarded {
		return errAlreadyOnboarded
	}
	next := s.data
	if password != "" {
		hash, err := hashPassword(password)
		if err != nil {
			return err
		}
		next.PasswordHash = hash
	}
	next.Onboarded = true
	next.OnboardedAt = time.Now().UTC()
	next.Settings = st
	next.SharedKey = sharedKey
	if err := s.save(next); err != nil {
		return err
	}
	s.data = next
	return nil
}

// setPassword sets the console password, only when none is set yet.
func (s *stateStore) setPassword(password string) error {
	hash, err := hashPassword(password)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data.PasswordHash != "" {
		return errors.New("a console password is already set")
	}
	next := s.data
	next.PasswordHash = hash
	if err := s.save(next); err != nil {
		return err
	}
	s.data = next
	return nil
}

func (s *stateStore) updateSettings(st settings) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.data
	next.Settings = st
	if err := s.save(next); err != nil {
		return err
	}
	s.data = next
	return nil
}

func (s *stateStore) save(p persisted) error {
	if s.path == "" {
		return nil
	}
	b, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

// checkPassword reports whether password matches the onboarding password.
func (s *stateStore) checkPassword(password string) bool {
	s.mu.RLock()
	hash := s.data.PasswordHash
	s.mu.RUnlock()
	if hash == "" {
		return false
	}
	return verifyPassword(hash, password)
}

// hasPassword reports whether a console password is set.
func (s *stateStore) hasPassword() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.data.PasswordHash != ""
}

// newSession creates a login session and returns its token.
func (s *stateStore) newSession() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	token := hex.EncodeToString(b)
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for k, exp := range s.sessions {
		if now.After(exp) {
			delete(s.sessions, k)
		}
	}
	s.sessions[hashToken(token)] = now.Add(s.ttl)
	return token, nil
}

// validSession reports whether token is a live session.
func (s *stateStore) validSession(token string) bool {
	if token == "" {
		return false
	}
	h := hashToken(token)
	s.mu.RLock()
	defer s.mu.RUnlock()
	for k, exp := range s.sessions {
		if subtle.ConstantTimeCompare([]byte(k), []byte(h)) == 1 {
			return time.Now().Before(exp)
		}
	}
	return false
}

func (s *stateStore) endSession(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.sessions, hashToken(token))
}

func hashToken(t string) string {
	sum := sha256.Sum256([]byte(t))
	return hex.EncodeToString(sum[:])
}
