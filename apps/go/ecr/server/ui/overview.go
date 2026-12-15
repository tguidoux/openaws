package ui

import (
	"context"

	"github.com/tguidoux/openaws/pkgs/v1/ecr"
	"github.com/tguidoux/openaws/pkgs/v1/server/admin"
)

// Overview is OpenECR's summary on the console home: the repository count.
func Overview(engine *ecr.Engine) admin.OverviewFunc {
	return func(ctx context.Context) (*admin.Overview, error) {
		repos := 0
		for token := ""; ; {
			page, next, err := engine.ListRepositories(ctx, 1000, token, nil, "")
			if err != nil {
				return nil, err
			}
			repos += len(page)
			if next == "" {
				break
			}
			token = next
		}
		return &admin.Overview{Stats: []admin.OverviewStat{{Label: "Repositories", Value: repos, Href: "/"}}}, nil
	}
}
