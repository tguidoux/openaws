package main

import (
	"sort"
	"sync"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/server/console"
)

// registered is a service known to the console.
type registered struct {
	console.Registration
	LastSeen time.Time
	// Static services come from the console config and never expire.
	Static bool
}

// registry tracks the services that registered with the console. Services
// that miss heartbeats for longer than ttl are hidden.
type registry struct {
	mu       sync.RWMutex
	services map[string]*registered
	ttl      time.Duration
	now      func() time.Time
}

func newRegistry(ttl time.Duration) *registry {
	return &registry{services: map[string]*registered{}, ttl: ttl, now: time.Now}
}

// upsert records a heartbeat.
func (r *registry) upsert(reg console.Registration, static bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.services[reg.Name] = &registered{Registration: reg, LastSeen: r.now(), Static: static}
}

// get returns a live service by name.
func (r *registry) get(name string) (registered, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	s, ok := r.services[name]
	if !ok || !r.alive(s) {
		return registered{}, false
	}
	return *s, true
}

// list returns the live services sorted by name.
func (r *registry) list() []registered {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]registered, 0, len(r.services))
	for _, s := range r.services {
		if r.alive(s) {
			out = append(out, *s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (r *registry) alive(s *registered) bool {
	return s.Static || r.now().Sub(s.LastSeen) <= r.ttl
}
