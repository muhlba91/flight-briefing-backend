package db_test

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/db"
)

const testAttribution = "attribution:\n  name: Test eAIP\n  url: https://eaip.example.test/\n"

func TestCanonicalSeedHash_IgnoresAndValidatesAttribution(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile(seedFixturePath())
	require.NoError(t, err)
	fixture := string(raw)
	want, err := db.CanonicalSeedHash([]byte(fixture))
	require.NoError(t, err)
	got, err := db.CanonicalSeedHash([]byte(fixture + testAttribution))
	require.NoError(t, err)
	assert.Equal(t, want, got)

	for name, attribution := range map[string]string{
		"name only":         "attribution: {name: Test eAIP}\n",
		"url only":          "attribution: {url: \"https://eaip.example.test/\"}\n",
		"empty":             "attribution: {}\n",
		"blank name":        "attribution: {name: \" \", url: \"https://eaip.example.test/\"}\n",
		"long name":         "attribution: {name: " + strings.Repeat("a", 129) + ", url: \"https://e.test/\"}\n",
		"NUL in name":       "attribution: {name: \"a\\0b\", url: \"https://e.test/\"}\n",
		"line break":        "attribution: {name: \"a\\nb\", url: \"https://e.test/\"}\n",
		"NUL in url":        "attribution: {name: Test, url: \"https://e.test/\\0\"}\n",
		"http url":          "attribution: {name: Test, url: \"http://e.test/\"}\n",
		"unknown key":       "attribution: {name: Test, url: \"https://e.test/\", terms: x}\n",
		"url without host":  "attribution: {name: Test, url: \"https://:443\"}\n",
		"url with userinfo": "attribution: {name: Test, url: \"https://a@e.test/\"}\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, hashErr := db.CanonicalSeedHash([]byte(fixture + attribution))
			require.ErrorIs(t, hashErr, db.ErrInvalidSeedData)
		})
	}

	_, err = db.CanonicalSeedHash([]byte(fixture + "attribution: {name: " + strings.Repeat("ä", 128) +
		", url: \"https://e.test/\"}\n"))
	require.NoError(t, err)
}

func TestLoadSeed_AttributionOfACitedEdition(t *testing.T) {
	ctx := context.Background()
	ownerPool, appPool, fixture := setupSeedCheckTest(ctx, t)
	_, err := db.LoadSeedBytes(ctx, ownerPool, []byte(fixture), db.SeedOptions{})
	require.NoError(t, err)
	citeCurrentSeed(ctx, t, appPool)

	stored := func() (string, *string, *string) {
		var version string
		var name, url *string
		require.NoError(t, ownerPool.QueryRow(ctx,
			`SELECT id::text || ' ' || hash, attribution_name, attribution_url FROM reference.reference_version`,
		).Scan(&version, &name, &url))
		return version, name, url
	}
	version, name, url := stored()
	assert.Nil(t, name)
	assert.Nil(t, url)

	check, err := db.CheckSeedBytes(ctx, ownerPool, []byte(fixture+testAttribution), db.SeedOptions{})
	require.NoError(t, err)
	assert.Empty(t, check.Changes)
	assert.Contains(t, check.String(), "attribution: Test eAIP, https://eaip.example.test/ (current: none)\n")

	_, err = db.LoadSeedBytes(ctx, ownerPool, []byte(fixture+testAttribution), db.SeedOptions{})
	require.NoError(t, err)
	after, name, url := stored()
	assert.Equal(t, version, after)
	require.NotNil(t, name)
	require.NotNil(t, url)
	assert.Equal(t, "Test eAIP", *name)
	assert.Equal(t, "https://eaip.example.test/", *url)

	check, err = db.CheckSeedBytes(ctx, ownerPool, []byte(fixture+testAttribution), db.SeedOptions{})
	require.NoError(t, err)
	assert.NotContains(t, check.String(), "attribution")
	check, err = db.CheckSeedBytes(ctx, ownerPool, []byte(fixture), db.SeedOptions{})
	require.NoError(t, err)
	assert.Contains(t, check.String(), "attribution: none (current: Test eAIP, https://eaip.example.test/)\n")

	_, err = db.LoadSeedBytes(ctx, ownerPool, []byte(fixture), db.SeedOptions{})
	require.NoError(t, err)
	_, name, url = stored()
	assert.Nil(t, name)
	assert.Nil(t, url)

	_, err = ownerPool.Exec(ctx, `UPDATE reference.reference_version SET attribution_name = 'half'`)
	assertPGCode(t, err, "23514")
}

func TestLoadSeed_AttributionOfAnUncitedEdition(t *testing.T) {
	ctx := context.Background()
	ownerPool, _, fixture := setupSeedCheckTest(ctx, t)

	for _, tc := range []struct {
		document string
		want     int
	}{
		{document: fixture + testAttribution, want: 1},
		{document: fixture, want: 0},
		// surrounding spaces are not stored
		{document: fixture + strings.Replace(testAttribution, "Test eAIP", `" Test eAIP "`, 1), want: 1},
	} {
		_, err := db.LoadSeedBytes(ctx, ownerPool, []byte(tc.document), db.SeedOptions{})
		require.NoError(t, err)
		var attributed int
		require.NoError(t, ownerPool.QueryRow(ctx,
			`SELECT count(*) FROM reference.reference_version WHERE attribution_name = 'Test eAIP'`,
		).Scan(&attributed))
		assert.Equal(t, tc.want, attributed)
	}
}
