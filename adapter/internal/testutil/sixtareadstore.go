package testutil

import (
	"context"
	"errors"
	"slices"
	"sync"

	"github.com/percona/pds/adapter/internal/store"
)

// SixtaReadStore keeps Sixta reads in memory with the semantics the service
// relies on: one row for each Team, database and kind, replaced by a later save.
type SixtaReadStore struct {
	mu    sync.Mutex
	rows  map[readKey]store.SixtaRead
	teams map[uint]uint
}

type readKey struct {
	team     uint
	database string
	kind     string
}

// NewSixtaReadStore returns an empty store. teams maps each Team to its
// Organization.
func NewSixtaReadStore(teams map[uint]uint) *SixtaReadStore {
	return &SixtaReadStore{rows: map[readKey]store.SixtaRead{}, teams: teams}
}

// Save stores a read, replacing the earlier one of the same Team, database and
// kind.
func (f *SixtaReadStore) Save(_ context.Context, row store.SixtaRead) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.rows[readKey{row.TeamID, row.DatabaseID, row.Kind}] = row

	return nil
}

// Get returns the Team's read of a database for one kind.
func (f *SixtaReadStore) Get(_ context.Context, team uint, databaseID, kind string) (store.SixtaRead, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	row, ok := f.rows[readKey{team, databaseID, kind}]
	if !ok {
		return store.SixtaRead{}, store.ErrSixtaReadNotFound
	}

	return row, nil
}

// List returns every read of a database the Team owns, ordered by kind.
func (f *SixtaReadStore) List(_ context.Context, team uint, databaseID string) ([]store.SixtaRead, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	var out []store.SixtaRead
	for key, row := range f.rows {
		if key.team == team && key.database == databaseID {
			out = append(out, row)
		}
	}
	slices.SortFunc(out, func(a, b store.SixtaRead) int {
		switch {
		case a.Kind < b.Kind:
			return -1
		case a.Kind > b.Kind:
			return 1
		}

		return 0
	})

	return out, nil
}

// DeleteDatabases deletes the Team's reads of the databases.
func (f *SixtaReadStore) DeleteDatabases(_ context.Context, team uint, databaseIDs []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	for key := range f.rows {
		if key.team == team && slices.Contains(databaseIDs, key.database) {
			delete(f.rows, key)
		}
	}

	return nil
}

// DeleteOrganization deletes every read made for the Organization.
func (f *SixtaReadStore) DeleteOrganization(_ context.Context, organization uint) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	for key, row := range f.rows {
		if row.OrganizationID == organization {
			delete(f.rows, key)
		}
	}

	return nil
}

// TeamOrganization returns the Organization a Team belongs to.
func (f *SixtaReadStore) TeamOrganization(_ context.Context, team uint) (uint, error) {
	organization, ok := f.teams[team]
	if !ok {
		return 0, errors.New("no such team")
	}

	return organization, nil
}

// Count is how many reads are stored, for a test that checks nothing was.
func (f *SixtaReadStore) Count() int {
	f.mu.Lock()
	defer f.mu.Unlock()

	return len(f.rows)
}
