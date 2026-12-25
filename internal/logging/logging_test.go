package logging_test

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/muhlba91/flight-briefing-backend/internal/logging"
)

func TestNew_RequestIDIsWrittenOnce(t *testing.T) {
	t.Parallel()

	ctx := logging.WithRequestID(context.Background(), "from-context")
	for name, tc := range map[string]struct {
		attr slog.Attr
		want string
	}{
		"of the context":     {slog.String("component", "test"), "from-context"},
		"of the logger wins": {slog.String(logging.KeyRequestID, "from-logger"), "from-logger"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var out bytes.Buffer
			slog.New(logging.New(&out).Handler().WithAttrs([]slog.Attr{tc.attr})).InfoContext(ctx, "line")

			assert.Contains(t, out.String(), `"request_id":"`+tc.want+`"`)
			assert.Equal(t, 1, strings.Count(out.String(), `"request_id"`))
		})
	}
}
