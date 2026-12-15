package ui

import (
	"context"

	"github.com/tguidoux/openaws/pkgs/v1/s3"
	"github.com/tguidoux/openaws/pkgs/v1/server/admin"
)

// Overview is OpenS3's summary on the console home: the bucket count. Object
// counts would need a scan of every bucket, so they are left out.
func Overview(engine *s3.Engine) admin.OverviewFunc {
	return func(ctx context.Context) (*admin.Overview, error) {
		buckets, err := engine.ListBuckets(ctx, "")
		if err != nil {
			return nil, err
		}
		return &admin.Overview{Stats: []admin.OverviewStat{{Label: "Buckets", Value: len(buckets), Href: "/"}}}, nil
	}
}
