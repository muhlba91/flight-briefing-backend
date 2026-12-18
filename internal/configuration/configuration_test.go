package configuration_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/muhlba91/flight-briefing-backend/internal/configuration"
)

func TestParse(t *testing.T) {
	defaults := configuration.Config{APIAddress: ":8080", InternalAddress: ":9090"}

	tests := []struct {
		name     string
		args     []string
		api      string
		internal string
		expected configuration.Config
	}{
		{name: "defaults", args: []string{"serve"}, expected: defaults},
		{
			name:     "environment",
			args:     []string{"serve"},
			api:      ":1",
			internal: ":2",
			expected: configuration.Config{APIAddress: ":1", InternalAddress: ":2"},
		},
		{
			name:     "flags take precedence",
			args:     []string{"serve", "--api-address", ":3", "--internal-address=:4"},
			api:      ":1",
			internal: ":2",
			expected: configuration.Config{APIAddress: ":3", InternalAddress: ":4"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// an empty variable counts as unset, which also hides the environment of the test run
			t.Setenv("API_ADDRESS", tc.api)
			t.Setenv("INTERNAL_ADDRESS", tc.internal)

			got, err := configuration.Parse(tc.args)

			require.NoError(t, err)
			assert.Equal(t, tc.expected, *got)
		})
	}
}

func TestParse_Errors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		args []string
	}{
		{name: "no command"},
		{name: "unknown command", args: []string{"nope"}},
		{name: "unknown flag", args: []string{"serve", "--nope"}},
		{name: "argument", args: []string{"serve", "nope"}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := configuration.Parse(tc.args)

			require.Error(t, err)
			assert.Nil(t, got)
		})
	}
}
