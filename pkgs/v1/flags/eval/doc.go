// Package eval is the OpenFlags evaluation engine: GrowthBook-compatible
// targeting conditions, deterministic hashing, percentage rollouts,
// prerequisites and A/B experiments.
//
// It is pure (no I/O, no server dependencies) so the server's evaluation
// endpoint and the Go client SDK (pkgs/v1/flags/client) share exactly the
// same semantics. The behaviour follows the GrowthBook SDK specification and
// is tested against its public test suite (tests/testdata/cases.json).
package eval
