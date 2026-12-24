package testutil

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/percona/pds/adapter/internal/store"
)

// SixtaStore keeps Sixta connections in memory with the semantics the service
// relies on: one row per Organization, an enabled or paused connection refused
// unless the write replaces it, and a disabled one that has lost its token.
type SixtaStore struct {
	mu     sync.Mutex
	rows   map[uint]*store.SixtaConnection
	tokens map[uint]string
}

// NewSixtaStore returns an empty SixtaStore.
func NewSixtaStore() *SixtaStore {
	return &SixtaStore{rows: map[uint]*store.SixtaConnection{}, tokens: map[uint]string{}}
}

// Get returns the Organization's connection.
func (f *SixtaStore) Get(_ context.Context, organization uint) (store.SixtaConnection, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	row, ok := f.rows[organization]
	if !ok {
		return store.SixtaConnection{}, store.ErrSixtaNotConnected
	}

	return *row, nil
}

// Token returns the Organization token.
func (f *SixtaStore) Token(_ context.Context, organization uint) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	token, ok := f.tokens[organization]
	if !ok || token == "" {
		return "", store.ErrSixtaNotConnected
	}

	return token, nil
}

// Connect stores an enabled connection.
func (f *SixtaStore) Connect(_ context.Context, in store.SixtaConnect) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	if row, ok := f.rows[in.OrganizationID]; ok && !in.Replace && (row.State == store.SixtaEnabled || row.State == store.SixtaPaused) {
		return store.ErrSixtaConnected
	}

	f.rows[in.OrganizationID] = &store.SixtaConnection{
		OrganizationID: in.OrganizationID, State: store.SixtaEnabled, Source: in.Source,
		SixtaOrganizationID: in.SixtaOrganizationID, Sealed: "sealed", EnabledBy: in.EnabledBy,
		EnabledAt: in.Now, UpdatedAt: in.Now,
	}
	f.tokens[in.OrganizationID] = in.Token

	return nil
}

// Transition moves the connection to a state, when it is in one of from.
func (f *SixtaStore) Transition(_ context.Context, organization uint, from []string, to string, now time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	row, ok := f.rows[organization]
	if !ok {
		return store.ErrSixtaNotConnected
	}
	if !slices.Contains(from, row.State) {
		return store.ErrSixtaState
	}

	row.State, row.UpdatedAt = to, now
	if to == store.SixtaDisabled {
		row.Sealed = ""
		delete(f.tokens, organization)
	}

	return nil
}

// SaveAllowance keeps the allowance Sixta last reported.
func (f *SixtaStore) SaveAllowance(_ context.Context, organization uint, a store.SixtaAllowance, now time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	row, ok := f.rows[organization]
	if !ok {
		return store.ErrSixtaNotConnected
	}

	row.AllowanceUsed, row.AllowanceLimit, row.AllowanceTalkURL, row.AllowanceAt = a.Used, a.Limit, a.TalkToSixtaURL, &now
	row.AllowanceResetsAt = nil
	if !a.ResetsAt.IsZero() {
		resets := a.ResetsAt
		row.AllowanceResetsAt = &resets
	}

	return nil
}

// Remove deletes the Organization's connection.
func (f *SixtaStore) Remove(_ context.Context, organization uint) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	delete(f.rows, organization)
	delete(f.tokens, organization)

	return nil
}

// Seed puts a connection in the store as it is, for a test that starts from a
// state the service would not write.
func (f *SixtaStore) Seed(row store.SixtaConnection, token string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.rows[row.OrganizationID] = &row
	if token != "" {
		f.tokens[row.OrganizationID] = token
	}
}
