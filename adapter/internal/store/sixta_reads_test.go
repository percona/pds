package store_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/percona/pds/adapter/internal/store"
)

func sixtaRead(team, organization uint, database, kind, report string) store.SixtaRead {
	return store.SixtaRead{
		TeamID: team, OrganizationID: organization, DatabaseID: database, Kind: kind, Engine: "postgresql",
		Severity: "warning", FindingCount: 1, ReadAt: time.Date(2026, 12, 9, 9, 0, 0, 0, time.UTC), Report: report,
		Findings: `[{"id":"a"}]`, FirstSeen: `{"a":"2026-12-09T09:00:00Z"}`,
	}
}

func TestSixtaReadsSaveReplacesTheReadOfTheSameDatabaseAndKind(t *testing.T) {
	db, admin := newOrganizationWithAdmin(t)
	reads := db.SixtaReads()
	require.NoError(t, reads.Save(t.Context(), sixtaRead(admin.TeamID, admin.OrganizationID, "spoke-a/pds.orders", "digest", "first")))
	require.NoError(t, reads.Save(t.Context(), sixtaRead(admin.TeamID, admin.OrganizationID, "spoke-a/pds.orders", "health", "health")))

	require.NoError(t, reads.Save(t.Context(), sixtaRead(admin.TeamID, admin.OrganizationID, "spoke-a/pds.orders", "digest", "second")))

	got, err := reads.List(t.Context(), admin.TeamID, "spoke-a/pds.orders")
	require.NoError(t, err)
	require.Len(t, got, 2, "one row for each kind")
	byKind := map[string]store.SixtaRead{}
	for _, row := range got {
		byKind[row.Kind] = row
	}
	assert.Equal(t, "second", byKind["digest"].Report)
	assert.Equal(t, "health", byKind["health"].Report)
	assert.JSONEq(t, `[{"id":"a"}]`, byKind["digest"].Findings)
	assert.JSONEq(t, `{"a":"2026-12-09T09:00:00Z"}`, byKind["digest"].FirstSeen)
}

func TestSixtaReadsAreServedToTheTeamThatOwnsTheDatabase(t *testing.T) {
	db, admin := newOrganizationWithAdmin(t)
	other, err := db.Identity().CreateTeam(t.Context(), admin.OrganizationID, "payments", time.Now())
	require.NoError(t, err)
	reads := db.SixtaReads()
	require.NoError(t, reads.Save(t.Context(), sixtaRead(admin.TeamID, admin.OrganizationID, "spoke-a/pds.orders", "digest", "mine")))

	got, err := reads.List(t.Context(), other.ID, "spoke-a/pds.orders")

	require.NoError(t, err)
	assert.Empty(t, got, "a Team with a database of the same id reads nothing of another Team's")
	_, err = reads.Get(t.Context(), other.ID, "spoke-a/pds.orders", "digest")
	require.ErrorIs(t, err, store.ErrSixtaReadNotFound)
}

func TestSixtaReadsDeleteDatabasesRemovesOnlyThoseOfTheTeam(t *testing.T) {
	db, admin := newOrganizationWithAdmin(t)
	other, err := db.Identity().CreateTeam(t.Context(), admin.OrganizationID, "payments", time.Now())
	require.NoError(t, err)
	reads := db.SixtaReads()
	for _, row := range []store.SixtaRead{
		sixtaRead(admin.TeamID, admin.OrganizationID, "spoke-a/pds.orders", "digest", "gone"),
		sixtaRead(admin.TeamID, admin.OrganizationID, "spoke-a/pds.orders", "health", "gone"),
		sixtaRead(admin.TeamID, admin.OrganizationID, "spoke-a/pds.users", "digest", "kept"),
		sixtaRead(other.ID, admin.OrganizationID, "spoke-a/pds.orders", "digest", "kept"),
	} {
		require.NoError(t, reads.Save(t.Context(), row))
	}

	require.NoError(t, reads.DeleteDatabases(t.Context(), admin.TeamID, []string{"spoke-a/pds.orders"}))

	gone, err := reads.List(t.Context(), admin.TeamID, "spoke-a/pds.orders")
	require.NoError(t, err)
	assert.Empty(t, gone)
	for _, c := range []struct {
		team     uint
		database string
	}{{admin.TeamID, "spoke-a/pds.users"}, {other.ID, "spoke-a/pds.orders"}} {
		kept, err := reads.List(t.Context(), c.team, c.database)
		require.NoError(t, err)
		assert.Len(t, kept, 1, c.database)
	}
	require.NoError(t, reads.DeleteDatabases(t.Context(), admin.TeamID, nil), "nothing to delete is fine")
}

func TestSixtaReadsDeleteOrganizationRemovesEveryTeamOfItAndNoOtherOrganization(t *testing.T) {
	db, admin := newOrganizationWithAdmin(t)
	second, err := db.Identity().CreateTeam(t.Context(), admin.OrganizationID, "payments", time.Now())
	require.NoError(t, err)
	stranger, err := db.Identity().CreateOrganization(t.Context(), newcomer("auth0|grace", "Globex"), time.Now())
	require.NoError(t, err)
	reads := db.SixtaReads()
	for _, row := range []store.SixtaRead{
		sixtaRead(admin.TeamID, admin.OrganizationID, "spoke-a/pds.orders", "digest", "gone"),
		sixtaRead(second.ID, admin.OrganizationID, "spoke-b/pds.orders", "health", "gone"),
		sixtaRead(stranger.TeamID, stranger.OrganizationID, "spoke-a/pds.orders", "digest", "kept"),
	} {
		require.NoError(t, reads.Save(t.Context(), row))
	}

	require.NoError(t, reads.DeleteOrganization(t.Context(), admin.OrganizationID))

	for _, c := range []struct {
		team     uint
		database string
	}{{admin.TeamID, "spoke-a/pds.orders"}, {second.ID, "spoke-b/pds.orders"}} {
		rows, err := reads.List(t.Context(), c.team, c.database)
		require.NoError(t, err)
		assert.Empty(t, rows, c.database)
	}
	kept, err := reads.List(t.Context(), stranger.TeamID, "spoke-a/pds.orders")
	require.NoError(t, err)
	assert.Len(t, kept, 1)
}

func TestSixtaReadsTeamOrganizationNamesTheOrganizationOfTheTeam(t *testing.T) {
	db, admin := newOrganizationWithAdmin(t)
	reads := db.SixtaReads()

	got, err := reads.TeamOrganization(t.Context(), admin.TeamID)

	require.NoError(t, err)
	assert.Equal(t, admin.OrganizationID, got)
	_, err = reads.TeamOrganization(t.Context(), 999999)
	require.Error(t, err)
}
