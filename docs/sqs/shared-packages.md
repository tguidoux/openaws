# SQS Packages

This document describes the SQS-specific packages in `pkgs/v1/sqs/`. The packages shared
by every openaws service (config, credentials, environment, id, kv, logger) live in
`pkgs/v1/common/` and are documented in [docs/shared-packages.md](../shared-packages.md).

## Package Overview

```
pkgs/v1/sqs/
└── queue/                    # Queue engine — the core domain
    ├── queue.go              # Queue struct, attribute access, URL/ARN construction
    ├── manager.go            # QueueManager — lifecycle, lookup, DLQ wiring
    ├── attributes.go         # QueueAttributes — thread-safe, atomic batch updates
    ├── limits.go             # SQS limit enforcement (Strict/Relaxed modes)
    ├── errors.go             # SQS error factory functions
    ├── dlq/                  # RedrivePolicy parsing, MoveTaskManager
    ├── types/                # Message, SQSError, constants — no circular deps
    └── store/
        ├── store.go          # Store interface, StoreFactory, StoreConfig
        ├── memory/           # In-memory store (FIFO, DLQ, visibility timers)
        ├── sqlite/           # SQLite persistent store
        └── badger/           # BadgerDB persistent store
```

The SQS server authenticates requests with credentials from
[`pkgs/v1/common/credentials`](../shared-packages.md#credentials); queue data uses the
service-specific `Store` implementations above (not the shared `kv` store).

---

## queue

**Import:** `github.com/tguidoux/openaws/pkgs/v1/sqs/queue`

The queue engine package provides the core SQS-compatible messaging functionality. It
can be used as a standalone Go library or as the backend for the openaws SQS server.

### Sub-packages

| Package | Import Path | Description |
|---------|-------------|-------------|
| `queue` | `.../pkgs/v1/sqs/queue` | `QueueManager`, `Queue`, `QueueAttributes`, `Limits`, error types |
| `queue/types` | `.../pkgs/v1/sqs/queue/types` | `Message`, `MessageAttribute`, `SQSError` interface, constants |
| `queue/dlq` | `.../pkgs/v1/sqs/queue/dlq` | `RedrivePolicy` struct and parser |
| `queue/store` | `.../pkgs/v1/sqs/queue/store` | `Store` interface, `StoreFactory`, `StoreConfig`, `RedriveFunc` |
| `queue/store/memory` | `.../pkgs/v1/sqs/queue/store/memory` | In-memory `MemoryStore` implementation |
| `queue/store/sqlite` | `.../pkgs/v1/sqs/queue/store/sqlite` | Persistent `SQLiteStore` implementation |
| `queue/store/badger` | `.../pkgs/v1/sqs/queue/store/badger` | Persistent `BadgerDB` implementation |

### Key Types

- **`QueueManager`** — Manages multiple queues, creates stores via `StoreFactory`
- **`Queue`** — Single queue with attributes, tags, and underlying `Store`
- **`Store` interface** — Storage contract (SendMessage, ReceiveMessages, DeleteMessage, etc.)
- **`StoreFactory`** — Function type that creates a `Store` per queue
- **`StoreConfig`** — FIFO/DLQ configuration passed to stores
- **`RedrivePolicy`** — DLQ configuration parsed from JSON

### Features

- 20 SQS API actions implemented
- FIFO queues with message groups, deduplication, and sequence numbers
- Dead-letter queues with automatic redrive
- Message attributes and system attributes
- Dual protocol support (Query + JSON)
- Long polling with `WaitTimeSeconds`
- Pluggable storage (MemoryStore + SQLiteStore + BadgerDB)
- Signed receipt handles (HMAC-SHA256)

> **See:** [Queue Library](queue-library.md) for detailed API documentation and usage examples.
