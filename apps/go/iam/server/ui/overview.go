package ui

import (
	"context"

	"github.com/tguidoux/openaws/pkgs/v1/iam"
	"github.com/tguidoux/openaws/pkgs/v1/server/admin"
)

// Overview is OpenIAM's summary on the console home: the entity counts of the
// account summary. OpenIAM keeps no change history.
func Overview(engine *iam.Engine) admin.OverviewFunc {
	return func(context.Context) (*admin.Overview, error) {
		s, err := engine.AccountSummary()
		if err != nil {
			return nil, err
		}
		return &admin.Overview{Stats: []admin.OverviewStat{
			{Label: "Users", Value: s["Users"], Href: "/users"},
			{Label: "Roles", Value: s["Roles"], Href: "/roles"},
			{Label: "Groups", Value: s["Groups"], Href: "/groups"},
			{Label: "Policies", Value: s["Policies"], Href: "/policies"},
		}}, nil
	}
}
