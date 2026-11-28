// Package tickets holds the domain logic of the OpenTickets service.
// The scaffold ships a minimal placeholder; implement the real engine here
// and keep wire-protocol concerns in apps/go/tickets/server.
package tickets

// Engine is the domain engine of the OpenTickets service. The scaffold ships
// an empty placeholder; add state (stores, managers) as you implement real
// AWS actions in the server's handlers package.
type Engine struct{}

// New creates an Engine.
func New() *Engine {
	return &Engine{}
}
