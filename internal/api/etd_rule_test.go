package api_test

import (
	"context"
	"io"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/api"
	"github.com/muhlba91/flight-briefing-backend/internal/auth"
	"github.com/muhlba91/flight-briefing-backend/internal/logging"
)

func TestAPI_ETDDefaultRuleAllowList(t *testing.T) {
	appPool := openIntegrationPools(t)
	ctx := context.Background()
	user, err := auth.NewPGStore(appPool).UpsertUserAndBootstrap(ctx, "sub-etd-rule", "etd@example.test")
	require.NoError(t, err)
	ctx = auth.WithSession(ctx, auth.Session{UserID: user.ID, OIDCSub: user.OIDCSub})
	h := api.NewHandler(appPool, logging.New(io.Discard))

	patch := func(t *testing.T, rule string) api.PatchSettingsResponseObject {
		t.Helper()
		r := api.EtdDefaultRule(rule)
		resp, patchErr := h.PatchSettings(ctx, api.PatchSettingsRequestObject{
			Body: &api.SettingsPatch{EtdDefaultRule: &r},
		})
		require.NoError(t, patchErr)
		return resp
	}
	importRule := func(t *testing.T, rule string) api.CreateImportResponseObject {
		t.Helper()
		resp, importErr := h.CreateImport(ctx, api.CreateImportRequestObject{Body: &api.ImportRequest{
			Kind: api.Pilot,
			Document: "format_version: 1\nkind: pilot\nhome_base: LZZ1\nnight_vfr_privilege: false\n" +
				"display:\n  etd_default_rule: " + rule + "\n",
		}})
		require.NoError(t, importErr)
		return resp
	}
	storedRule := func(t *testing.T) *api.EtdDefaultRule {
		t.Helper()
		resp, meErr := h.GetMe(ctx, api.GetMeRequestObject{})
		require.NoError(t, meErr)
		me, ok := resp.(api.GetMe200JSONResponse)
		require.True(t, ok)
		return me.Settings.EtdDefaultRule
	}

	for _, rule := range []string{"next_hour", "plus_30m", "plus_1h", "plus_2h"} {
		_, ok := patch(t, rule).(api.PatchSettings200JSONResponse)
		require.True(t, ok, rule)
		require.NotNil(t, storedRule(t))
		assert.Equal(t, rule, string(*storedRule(t)))
	}

	for _, rule := range []string{"tomorrow", "PLUS_1H", " plus_1h ", ""} {
		rejected, ok := patch(t, rule).(api.PatchSettings422JSONResponse)
		require.True(t, ok, "patch %q", rule)
		assert.Equal(t, "invalid_etd_default_rule", rejected.Messages[0].Code)
	}

	rejected, ok := importRule(t, "tomorrow").(api.CreateImport422JSONResponse)
	require.True(t, ok)
	assert.Equal(t, "invalid_etd_default_rule", rejected.Messages[0].Code)
	require.NotNil(t, rejected.Messages[0].Field)
	assert.Equal(t, "display.etd_default_rule", *rejected.Messages[0].Field)
	_, ok = importRule(t, "plus_30m").(api.CreateImport200JSONResponse)
	require.True(t, ok)
	require.NotNil(t, storedRule(t))
	assert.Equal(t, "plus_30m", string(*storedRule(t)))

	// a value stored before the allow-list existed reads as none
	_, err = appPool.Exec(ctx, `UPDATE app.settings SET etd_default_rule = 'tomorrow' WHERE user_id = $1`, user.ID)
	require.NoError(t, err)
	assert.Nil(t, storedRule(t))
}
