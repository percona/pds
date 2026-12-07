package agent

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/percona/pds/adapter/internal/hub"
)

const (
	// capacityEvery is how long a reading of the nodes stands. It lists every
	// pod in the cluster, which is too much to repeat on each beat.
	capacityEvery = time.Minute
	// capacityReadTimeout bounds one reading, so a slow API server delays a
	// beat by this much at most.
	capacityReadTimeout = 10 * time.Second
	// maxCapacityNodes keeps the report inside the size the control plane
	// accepts for a heartbeat. A cluster with more nodes reports none, which
	// the control plane reads as unknown rather than as a partial list.
	maxCapacityNodes = 250
)

// capacitySeen is the last reading, when it was attempted, and the last error
// that was logged.
type capacitySeen struct {
	at     time.Time
	report *hub.EnvironmentCapacity
	err    string
}

// reportedCapacity is the node capacity this beat carries, or nil when this
// agent reports none. Between readings it repeats the last one. A failed
// reading keeps the last good report rather than turning a known capacity back
// into unknown: the report carries the time it was read, so how old it is
// stays visible. It is retried after the next interval.
func reportedCapacity(ctx context.Context, opts Options, now time.Time) *hub.EnvironmentCapacity {
	if opts.Capacity == nil {
		return nil
	}
	every := opts.CapacityEvery
	if every <= 0 {
		every = capacityEvery
	}
	seen := opts.capacity
	if seen == nil {
		seen = &capacitySeen{}
	}
	if !seen.at.IsZero() && now.Sub(seen.at) < every {
		return seen.report
	}
	seen.at = now

	readCtx, cancel := context.WithTimeout(ctx, capacityReadTimeout)
	defer cancel()
	nodes, err := opts.Capacity(readCtx)
	if err == nil && len(nodes) > maxCapacityNodes {
		err = fmt.Errorf("%d nodes is more than the %d a heartbeat reports", len(nodes), maxCapacityNodes)
	}
	if err != nil {
		if err.Error() != seen.err {
			seen.err = err.Error()
			opts.Logger.WarnContext(ctx, "heartbeat capacity read failed", slog.String("err", err.Error()))
		}

		return seen.report
	}
	seen.err = ""
	seen.report = &hub.EnvironmentCapacity{At: now, Nodes: nodes}

	return seen.report
}
