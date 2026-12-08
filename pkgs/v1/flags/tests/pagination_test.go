package tests

import (
	"encoding/base64"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/pkgs/v1/flags"
)

// TestListHostedConfigurationVersionsPagesNewestFirst walks every page of
// the versions of a profile and checks that the pages join up, in newest
// first order, without gaps or repeats.
func TestListHostedConfigurationVersionsPagesNewestFirst(t *testing.T) {
	f := newFixture(t)
	const total = 23
	for i := 1; i <= total; i++ {
		f.createVersion(t, checkoutDoc)
	}

	var numbers []int
	pages := 0
	for token := ""; ; {
		page, err := f.e.ListHostedConfigurationVersions(f.app.Id, f.profile.Id, "", 4, token)
		require.NoError(t, err)
		require.NotEmpty(t, page.Items, "page %d is empty while a next token was issued", pages)
		for _, v := range page.Items {
			numbers = append(numbers, v.VersionNumber)
			assert.Nil(t, v.Content, "listings do not return the content")
		}
		pages++
		if page.NextToken == "" {
			break
		}
		token = page.NextToken
	}
	assert.Equal(t, 6, pages)
	require.Len(t, numbers, total)
	for i, n := range numbers {
		assert.Equal(t, total-i, n, "versions are listed newest first")
	}
}

// TestListDeploymentsPagesNewestFirst does the same for the deployments of
// an environment.
func TestListDeploymentsPagesNewestFirst(t *testing.T) {
	f := newFixture(t)
	f.createVersion(t, checkoutDoc)
	const total = 17
	for i := 0; i < total; i++ {
		_, err := f.e.StartDeployment(f.ctx, f.app.Id, f.env.Id, flags.StartDeploymentInput{
			DeploymentStrategyId: flags.StrategyAllAtOnce, ConfigurationProfileId: f.profile.Id, ConfigurationVersion: "1",
		})
		require.NoError(t, err)
		// One deployment at a time per environment: let it bake.
		f.clock.Advance(11 * time.Minute)
		require.NoError(t, f.e.Tick())
	}

	var numbers []int
	for token := ""; ; {
		page, err := f.e.ListDeployments(f.app.Id, f.env.Id, 5, token)
		require.NoError(t, err)
		for _, d := range page.Items {
			numbers = append(numbers, d.DeploymentNumber)
		}
		if page.NextToken == "" {
			break
		}
		token = page.NextToken
	}
	require.Len(t, numbers, total)
	for i, n := range numbers {
		assert.Equal(t, total-i, n, "deployments are listed newest first")
	}
}

// TestListVersionsAcceptsOffsetTokens checks that tokens issued before the
// key cursor (offsets) still select the same page.
func TestListVersionsAcceptsOffsetTokens(t *testing.T) {
	f := newFixture(t)
	for i := 1; i <= 9; i++ {
		f.createVersion(t, checkoutDoc)
	}
	page, err := f.e.ListHostedConfigurationVersions(f.app.Id, f.profile.Id, "", 0, offsetToken(3))
	require.NoError(t, err)
	require.Len(t, page.Items, 6)
	assert.Equal(t, 6, page.Items[0].VersionNumber)
}

// offsetToken builds a NextToken in the offset format the engine issued
// before key cursors (base64 of the decimal offset).
func offsetToken(n int) string {
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.Itoa(n)))
}
