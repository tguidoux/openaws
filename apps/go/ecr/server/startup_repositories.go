package main

import (
	"context"
	"fmt"

	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/ecr"
)

// seedStartupRepositories creates the repositories listed in
// startup.repositories, skipping ones that already exist (by name).
func seedStartupRepositories(engine *ecr.Engine, repos []StartupRepository, log logger.LoggerInterface) error {
	ctx := context.Background()
	for _, sr := range repos {
		if _, err := engine.GetRepository(ctx, sr.Name); err == nil {
			continue
		} else if !ecr.IsNotFound(err) {
			return fmt.Errorf("startup repository %q: %w", sr.Name, err)
		}
		if _, err := engine.CreateRepository(ctx, ecr.CreateRepositoryInput{
			RepositoryName:     sr.Name,
			ImageTagMutability: sr.ImageTagMutability,
			ScanOnPush:         sr.ScanOnPush,
			Tags:               sr.Tags,
		}); err != nil {
			return fmt.Errorf("startup repository %q: %w", sr.Name, err)
		}
		log.Infof("created startup repository %q", sr.Name)
	}
	return nil
}
