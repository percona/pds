package agent

import (
	"context"
	"log/slog"
	"time"

	"github.com/percona/pds/adapter/internal/engine"
	"github.com/percona/pds/adapter/internal/engine/mongodb"
	"github.com/percona/pds/adapter/internal/engine/postgresql"
)

// maxCleanupPasses bounds the passes spent on one deleted database, so an
// environment that refuses the deletes does not try on every beat forever.
const maxCleanupPasses = 20

// sweepBudget bounds one beat's whole sweep, so slow deletes cannot hold the
// heartbeat past the hub's stale window.
const sweepBudget = 10 * time.Second

type cleanupKey struct{ namespace, name string }

type pendingCleanup struct {
	engine string
	passes int
}

type cleanupState struct {
	// seen is the databases of swept engines the last list held, mapped to
	// their engine.
	seen map[cleanupKey]string
	// pending is the databases gone from the list, with their engine and the
	// passes run.
	pending map[cleanupKey]pendingCleanup
}

func newCleanupState() *cleanupState {
	return &cleanupState{
		seen:    map[cleanupKey]string{},
		pending: map[cleanupKey]pendingCleanup{},
	}
}

func needsCleanup(engineID string) bool {
	return engineID == postgresql.EngineID || engineID == mongodb.EngineID
}

// sweepDeleted removes the Secrets a deleted PostgreSQL or MongoDB database
// leaves behind. The PostgreSQL operator deletes them on termination and then
// recreates them a second later while finishing, and deleting a restored
// MongoDB database leaves its copied users and encryption Secrets behind. A
// pass that removed something is therefore followed by another, and the
// cleanup ends with the first pass that finds nothing. A database whose name
// is listed again under any engine is never swept: its Secrets belong to the
// new database (MySQL and MongoDB share the users Secret name). A failed pass
// is logged and tried again on the next beat, and the heartbeat never waits on
// it.
//
// Deleting a database is the only trigger, so a database this agent never saw
// listed is left alone, and so is a restart's worth of memory: a cleanup owed
// across a restart is not run.
func sweepDeleted(ctx context.Context, opts Options, listed []engine.Instance) {
	state := opts.cleanup
	if opts.Cleanup == nil || state == nil {
		return
	}

	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}

	present := map[cleanupKey]struct{}{}
	current := map[cleanupKey]string{}
	for _, item := range listed {
		key := cleanupKey{item.Namespace, item.Name}
		present[key] = struct{}{}
		if needsCleanup(item.Engine) {
			current[key] = item.Engine
		}
	}
	for key, engineID := range state.seen {
		if _, ok := present[key]; !ok {
			state.pending[key] = pendingCleanup{engine: engineID}
		}
	}
	state.seen = current

	ctx, cancelSweep := context.WithTimeout(ctx, sweepBudget)
	defer cancelSweep()

	for key, entry := range state.pending {
		if _, ok := present[key]; ok {
			delete(state.pending, key)

			continue
		}
		if ctx.Err() != nil {
			return
		}
		// The list above is older than the deletes this pass makes, and a
		// database with the same name may have been created since, under this
		// or another engine. Look once more.
		foundEngine, exists, err := presentEngine(ctx, opts, key)
		if err != nil {
			logger.WarnContext(ctx, "cleanup of a deleted database could not confirm it is gone",
				slog.String("database", key.name),
				slog.String("err", err.Error()),
			)

			continue
		}
		if exists {
			if needsCleanup(foundEngine) {
				state.seen[key] = foundEngine
			}
			delete(state.pending, key)

			continue
		}

		removed, err := opts.Cleanup(ctx, entry.engine, key.namespace, key.name)
		entry.passes++
		switch {
		case err != nil:
			logger.WarnContext(ctx, "cleanup of a deleted database failed",
				slog.String("engine", entry.engine),
				slog.String("database", key.name),
				slog.String("namespace", key.namespace),
				slog.Int("pass", entry.passes),
				slog.String("err", err.Error()),
			)
		case removed == 0:
			delete(state.pending, key)

			continue
		}
		if entry.passes >= maxCleanupPasses {
			logger.ErrorContext(ctx, "cleanup of a deleted database gave up",
				slog.String("engine", entry.engine),
				slog.String("database", key.name),
				slog.String("namespace", key.namespace),
			)
			delete(state.pending, key)

			continue
		}
		state.pending[key] = entry
	}
}

// presentEngine lists the databases again and reports whether any database
// with key exists, along with its engine. An agent with no database service
// has nothing to ask and takes the earlier list as the answer.
func presentEngine(ctx context.Context, opts Options, key cleanupKey) (string, bool, error) {
	if opts.Databases == nil {
		return "", false, nil
	}
	items, err := opts.Databases.List(ctx)
	if err != nil {
		return "", false, err
	}
	for _, item := range items {
		if item.Namespace == key.namespace && item.Name == key.name {
			return item.Engine, true, nil
		}
	}

	return "", false, nil
}
