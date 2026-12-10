package api

import (
	"context"

	"github.com/percona/pds/adapter/internal/engine"
	"github.com/percona/pds/adapter/internal/hub"
)

// observeSixtaHealth hands an accepted beat to the health check trigger, which
// queues a read for a database that has just finished a change PDS made. A beat
// that could not list databases says nothing about their phases.
func (s *Server) observeSixtaHealth(ctx context.Context, hubSvc *hub.Service, beat hub.Heartbeat, prev []engine.Instance) {
	if beat.OmitInstances {
		return
	}

	instances, _, _, _ := normalizeHeartbeat(beat)
	s.sixtaHealth.Observe(ctx, hubSvc, beat.Environment, prev, instances)
}
