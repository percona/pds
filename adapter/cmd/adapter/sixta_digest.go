package main

import (
	"context"

	"github.com/percona/pds/adapter/internal/auth"
	"github.com/percona/pds/adapter/internal/hub"
	"github.com/percona/pds/adapter/internal/service"
	"github.com/percona/pds/adapter/internal/store"
)

// startSixtaDigests starts the daily Sixta digest schedule on the hub. It starts
// nothing where there is no pipeline, no hub or no database to say which
// Organizations have Sixta enabled.
func startSixtaDigests(ctx context.Context, reads *service.SixtaReads, databases *service.Database, db *store.Starter) {
	if reads == nil || databases == nil || db == nil {
		return
	}

	hubFor := func(ctx context.Context, team uint) (*hub.Service, error) {
		return databases.Hub(auth.WithTeam(ctx, team))
	}

	go service.NewSixtaDigests(db.SixtaSchedule(), reads, hubFor, service.SixtaDigestOptions{}).Run(ctx)
}
