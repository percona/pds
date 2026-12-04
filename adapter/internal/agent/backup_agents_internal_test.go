package agent

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/percona/pds/adapter/internal/engine"
)

func TestBackupAgentSweepGetsTheListedDatabasesAndLogsWhatItDeleted(t *testing.T) {
	var buf bytes.Buffer
	var got []engine.Instance
	opts := Options{
		Logger: slog.New(slog.NewTextHandler(&buf, nil)),
		BackupAgents: func(_ context.Context, items []engine.Instance) (map[string]int, error) {
			got = items

			return map[string]int{"orders": 2}, nil
		},
	}
	items := []engine.Instance{{Name: "orders", Engine: "mongodb", Status: engine.Status{Phase: engine.PhaseUpdating}}}

	sweepBackupAgents(context.Background(), opts, items)

	assert.Equal(t, items, got)
	assert.Contains(t, buf.String(), "stale backup agent statuses deleted")
	assert.Contains(t, buf.String(), "database=orders")
	assert.Contains(t, buf.String(), "deleted=2")
}

func TestBackupAgentSweepFailureIsAWarning(t *testing.T) {
	var buf bytes.Buffer
	opts := Options{
		Logger: slog.New(slog.NewTextHandler(&buf, nil)),
		BackupAgents: func(context.Context, []engine.Instance) (map[string]int, error) {
			return nil, errors.New("clear the stale backup agent statuses of orders: auth error")
		},
	}

	sweepBackupAgents(context.Background(), opts, nil)

	assert.Contains(t, buf.String(), "level=WARN")
	assert.Contains(t, buf.String(), "auth error")
}

func TestBackupAgentSweepWithoutAPassDoesNothing(t *testing.T) {
	require.NotPanics(t, func() {
		sweepBackupAgents(context.Background(), Options{}, []engine.Instance{{Name: "orders"}})
	})
}
