package ui

import (
	"context"
	"fmt"
	"net/url"
	"sort"

	"github.com/tguidoux/openaws/pkgs/v1/server/admin"
	"github.com/tguidoux/openaws/pkgs/v1/sqs/queue"
	"github.com/tguidoux/openaws/pkgs/v1/sqs/queue/dlq"
)

// Overview is OpenSQS's summary on the console home: queue and message
// counts, and the dead-letter queues that hold messages (a consumer failed
// them maxReceiveCount times). OpenSQS keeps no change history.
func Overview(manager *queue.QueueManager) admin.OverviewFunc {
	return func(context.Context) (*admin.Overview, error) {
		queues := manager.ListQueues("")
		dlqs := map[string]bool{}
		for _, q := range queues {
			if rp, err := dlq.ParseRedrivePolicy(q.GetRedrivePolicy()); err == nil {
				dlqs[rp.DeadLetterTargetArn] = true
			}
		}
		available, inFlight := 0, 0
		var attention []admin.OverviewItem
		for _, q := range queues {
			c := q.MessageCounts()
			available += c.Available
			inFlight += c.InFlight
			if n := c.Available + c.InFlight + c.Delayed; n > 0 && dlqs[q.ARN(manager.Region(), manager.AccountID())] {
				attention = append(attention, admin.OverviewItem{
					Title:  fmt.Sprintf("%s holds %d %s", q.Name(), n, noun(n, "message")),
					Detail: "Dead-letter queue: these messages failed processing.",
					Href:   "/queues/" + url.PathEscape(q.Name()),
					Tone:   "danger",
				})
			}
		}
		sort.Slice(attention, func(i, j int) bool { return attention[i].Title < attention[j].Title })
		return &admin.Overview{
			Stats: []admin.OverviewStat{
				{Label: "Queues", Value: len(queues), Href: "/"},
				{Label: "Messages available", Value: available, Href: "/"},
				{Label: "Messages in flight", Value: inFlight, Href: "/"},
			},
			Attention: attention,
		}, nil
	}
}

func noun(n int, word string) string {
	if n == 1 {
		return word
	}
	return word + "s"
}
