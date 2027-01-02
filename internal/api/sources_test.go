package api_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/api"
	"github.com/muhlba91/flight-briefing-backend/internal/db"
)

func TestSources_AttributionAddedAfterTheBriefing(t *testing.T) {
	e := newJobsEnv(t, nil)
	ownerURL := os.Getenv("DB_OWNER_URL")

	created := e.create(t)
	e.run(t)
	require.Equal(t, api.BriefingJobStateSucceeded, awaitRun(e.ctx, t, e.h, created.Id).State)

	me := func() api.GetMe200JSONResponse {
		resp, err := e.h.GetMe(e.ctx, api.GetMeRequestObject{})
		require.NoError(t, err)
		out, ok := resp.(api.GetMe200JSONResponse)
		require.True(t, ok)
		return out
	}
	aerodromes := func() api.DataSource {
		snapshot := getFlight(e.ctx, t, e.h, created.Id).LatestSnapshot
		require.NotNil(t, snapshot)
		require.Len(t, snapshot.Sources, 2)
		assert.Equal(t, api.Weather, snapshot.Sources[0].Kind)
		assert.NotNil(t, snapshot.Sources[0].FetchedAt)
		assert.Equal(t, api.Aerodromes, snapshot.Sources[1].Kind)
		return snapshot.Sources[1]
	}

	source := aerodromes()
	assert.Equal(t, "Reference data prepared by the operator of this app", source.Name)
	assert.Nil(t, source.Url)
	assert.Equal(t, "261225-dev-r3", *source.Edition)
	assert.Nil(t, me().DefaultSeedAttribution)

	fixture, err := os.ReadFile(filepath.Join("..", "..", "deploy", "dev", "seed-fixture.yaml"))
	require.NoError(t, err)
	attributed := filepath.Join(t.TempDir(), "seed.yaml")
	require.NoError(t, os.WriteFile(attributed, append(fixture,
		"attribution:\n  name: Test eAIP\n  url: https://eaip.example.test/\n"...), 0o600))
	_, err = db.LoadSeedFile(context.Background(), ownerURL, attributed, db.SeedOptions{})
	require.NoError(t, err)

	source = aerodromes()
	assert.Equal(t, "Test eAIP", source.Name)
	require.NotNil(t, source.Url)
	assert.Equal(t, "https://eaip.example.test/", *source.Url)
	assert.Empty(t, getFlight(e.ctx, t, e.h, created.Id).ChangedProfiles)
	require.NotNil(t, me().DefaultSeedAttribution)
	assert.Equal(t, api.SeedAttribution{Name: "Test eAIP", Url: "https://eaip.example.test/"},
		*me().DefaultSeedAttribution)

	owner, err := db.OpenPool(e.ctx, ownerURL)
	require.NoError(t, err)
	defer owner.Close()
	_, err = owner.Exec(e.ctx, `UPDATE reference.source_manifest SET enabled = false`)
	require.NoError(t, err)
	assert.Nil(t, me().DefaultSeedAttribution)
	// a disabled edition was still used
	assert.Equal(t, "Test eAIP", aerodromes().Name)
}
