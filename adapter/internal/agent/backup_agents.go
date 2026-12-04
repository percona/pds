package agent

import (
	"context"
	"log/slog"
	"sort"
	"time"

	"github.com/percona/pds/adapter/internal/engine"
)

// backupAgentBudget bounds one beat's pass over stuck MongoDB databases. Each
// one signs in to its replica set, so it gets more room than a Kubernetes
// sweep.
const backupAgentBudget = 30 * time.Second

// sweepBackupAgents runs the stale backup agent pass over the listed
// databases. A failure is logged and the beat carries on: the pass backs off
// and tries again on a later beat.
func sweepBackupAgents(ctx context.Context, opts Options, listed []engine.Instance) {
	if opts.BackupAgents == nil {
		return
	}

	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}

	ctx, cancel := context.WithTimeout(ctx, backupAgentBudget)
	defer cancel()

	cleared, err := opts.BackupAgents(ctx, listed)
	if err != nil {
		logger.WarnContext(ctx, "stale backup agent statuses could not be cleared", slog.String("err", err.Error()))
	}
	names := make([]string, 0, len(cleared))
	for name := range cleared {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		logger.InfoContext(ctx, "stale backup agent statuses deleted",
			slog.String("database", name), slog.Int("deleted", cleared[name]))
	}
}
