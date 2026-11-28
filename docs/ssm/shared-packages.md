# SSM Packages

This document describes the SSM-specific packages in `pkgs/v1/ssm/`. The packages shared
by every openaws service (config, credentials, environment, id, kv, logger) live in
`pkgs/v1/common/` and are documented in [docs/shared-packages.md](../shared-packages.md).

## Package Overview

```
pkgs/v1/ssm/
├── agentproto/    # JSON wire types shared by the server and ssm-agent
├── agent/         # ssm-agent library (client, executor, PTY sessions)
├── ssmmessages/   # Session Manager binary framing and reliable stream
└── ssm/           # SSM domain services (see docs/ssm/architecture.md)
    ├── types/       # SSMError, error codes, Timestamp, pagination, ARNs, caller
    ├── kms/         # Local KMS (SecureString encryption)
    ├── tags/        # Resource tags
    ├── parameters/  # Parameter Store
    ├── documents/   # SSM documents
    ├── instances/   # Activations and managed instances
    ├── commands/    # Run Command
    ├── sessions/    # Session Manager lifecycle
    └── agenthub/    # Wake-ups for long-polling agents
```

All SSM domain services persist their records as JSON in a transactional
[`kv.Store`](../shared-packages.md#kv) and authenticate requests with credentials from
[`pkgs/v1/common/credentials`](../shared-packages.md#credentials).

---

## agentproto

**Import:** `github.com/tguidoux/openaws/pkgs/v1/ssm/agentproto`

Dependency-free JSON wire types for the agent API (`/agent/v1/*`), shared by the server
and `ssm-agent`. It has no dependencies on other openaws packages to avoid import cycles.

---

## agent

**Import:** `github.com/tguidoux/openaws/pkgs/v1/ssm/agent`

The `ssm-agent` implementation: `Client` (agent API), `Agent` (registration, heartbeats,
long poll), `Executor` (`aws:runShellScript`, `aws:runPowerShellScript`) and
`ShellSessionHandler` (PTY sessions). See [agent.md](agent.md).

---

## ssmmessages

**Import:** `github.com/tguidoux/openaws/pkgs/v1/ssm/ssmmessages`

Implements the Session Manager data channel framing (`ClientMessage`, 120-byte header +
payload, SHA-256 digest), acknowledge / channel_closed / handshake payloads, and `Stream`
— a reliable ordered stream with acknowledgements, retransmission and de-duplication.
It is wire compatible with `aws/session-manager-plugin`; see
[protocol.md](protocol.md#session-manager-data-channel).
