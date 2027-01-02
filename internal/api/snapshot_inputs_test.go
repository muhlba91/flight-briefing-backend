package api_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/muhlba91/flight-briefing-backend/internal/api"
	"github.com/muhlba91/flight-briefing-backend/internal/briefing"
)

func TestSnapshotInputs_NameAHeldReport(t *testing.T) {
	t.Parallel()

	inputs := api.SnapshotInputsForTest([]briefing.SnapshotInput{{Held: true}, {}})

	assert.Equal(t, new(true), inputs[0].Held)
	assert.Nil(t, inputs[1].Held)
}
