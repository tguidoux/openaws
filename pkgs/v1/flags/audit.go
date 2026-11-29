package flags

import (
	"context"
	"fmt"
	"strings"

	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
)

// recordAudit appends an audit event inside tx.
func (e *Engine) recordAudit(ctx context.Context, tx kv.Tx, ev AuditEvent) error {
	seq, err := nextCounter(tx, "audit")
	if err != nil {
		return err
	}
	ev.ID = numKey(seq)
	ev.Time = NewTime(e.now())
	ev.Actor = ActorFrom(ctx)
	if err := kv.PutJSON(tx, bucketAudit, ev.ID, ev); err != nil {
		return err
	}
	// Retention: drop the event that just fell out of the window.
	if old := seq - e.opts.AuditRetention; old > 0 {
		return tx.Delete(bucketAudit, numKey(old))
	}
	return nil
}

// AuditFilter selects audit events.
type AuditFilter struct {
	ApplicationId string
	ResourceID    string
	// Limit caps the number of events returned (default 100).
	Limit int
}

// ListAudit returns audit events, newest first.
func (e *Engine) ListAudit(f AuditFilter) ([]AuditEvent, error) {
	if f.Limit <= 0 {
		f.Limit = 100
	}
	var events []AuditEvent
	err := e.store.View(func(r kv.Reader) error {
		all, err := kv.ListJSON[AuditEvent](r, bucketAudit, "")
		if err != nil {
			return err
		}
		for i := len(all) - 1; i >= 0 && len(events) < f.Limit; i-- {
			ev := all[i]
			if f.ApplicationId != "" && ev.ApplicationId != f.ApplicationId {
				continue
			}
			if f.ResourceID != "" && !strings.Contains(ev.ResourceID, f.ResourceID) {
				continue
			}
			events = append(events, ev)
		}
		return nil
	})
	if events == nil {
		events = []AuditEvent{}
	}
	return events, err
}

func auditf(format string, args ...any) string { return fmt.Sprintf(format, args...) }
