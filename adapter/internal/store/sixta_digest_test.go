package store_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/percona/pds/adapter/internal/store"
)

func TestSixtaScheduleListsTheTeamsOfEnabledOrganizationsOnly(t *testing.T) {
	db, admin := newOrganizationWithAdmin(t)
	second, err := db.Identity().CreateTeam(t.Context(), admin.OrganizationID, "payments", time.Now())
	require.NoError(t, err)
	paused, err := db.Identity().CreateOrganization(t.Context(), newcomer("auth0|grace", "Globex"), time.Now())
	require.NoError(t, err)
	disabled, err := db.Identity().CreateOrganization(t.Context(), newcomer("auth0|linus", "Initech"), time.Now())
	require.NoError(t, err)
	_, err = db.Identity().CreateOrganization(t.Context(), newcomer("auth0|ken", "Hooli"), time.Now())
	require.NoError(t, err)
	cipher, err := store.NewCipher(testKey(51))
	require.NoError(t, err)
	sixta := db.Sixta(cipher)
	for _, org := range []uint{admin.OrganizationID, paused.OrganizationID, disabled.OrganizationID} {
		require.NoError(t, sixta.Connect(t.Context(), partnerConnection(org)))
	}
	require.NoError(t, sixta.Transition(t.Context(), paused.OrganizationID, []string{store.SixtaEnabled}, store.SixtaPaused, time.Now()))
	require.NoError(t, sixta.Transition(t.Context(), disabled.OrganizationID, []string{store.SixtaEnabled}, store.SixtaDisabled, time.Now()))

	got, err := db.SixtaSchedule().EnabledTeams(t.Context())

	require.NoError(t, err)
	assert.Equal(t, []uint{admin.TeamID, second.ID}, got, "every Team of an enabled Organization, and no other")
}

func TestSixtaScheduleReadsTheRegionsOfOneTeamsManagedEnvironments(t *testing.T) {
	db, admin := newOrganizationWithAdmin(t)
	other, err := db.Identity().CreateTeam(t.Context(), admin.OrganizationID, "payments", time.Now())
	require.NoError(t, err)
	me := db.ManagedEnvironments()
	_, err = me.Create(t.Context(), store.NewManagedEnvironment{
		ID: "0123456789ab", TeamID: admin.TeamID, Name: "orders", ConnectionID: "aaaaaaaaaaaa", Region: "eu-central-1",
	}, time.Now())
	require.NoError(t, err)
	_, err = me.Create(t.Context(), store.NewManagedEnvironment{
		ID: "ba9876543210", TeamID: other.ID, Name: "billing", ConnectionID: "aaaaaaaaaaaa", Region: "us-east-1",
	}, time.Now())
	require.NoError(t, err)

	got, err := db.SixtaSchedule().Regions(t.Context(), admin.TeamID)

	require.NoError(t, err)
	assert.Equal(t, map[string]string{"orders": "eu-central-1"}, got, "another Team's environment is not here")
}

func TestSixtaScheduleReadsWhenEachDatabaseWasLastReadForOneKind(t *testing.T) {
	db, admin := newOrganizationWithAdmin(t)
	other, err := db.Identity().CreateTeam(t.Context(), admin.OrganizationID, "payments", time.Now())
	require.NoError(t, err)
	reads := db.SixtaReads()
	digest := sixtaRead(admin.TeamID, admin.OrganizationID, "spoke-a/pds.orders", "digest", "d")
	require.NoError(t, reads.Save(t.Context(), digest))
	require.NoError(t, reads.Save(t.Context(), sixtaRead(admin.TeamID, admin.OrganizationID, "spoke-a/pds.orders", "health", "h")))
	require.NoError(t, reads.Save(t.Context(), sixtaRead(other.ID, admin.OrganizationID, "spoke-a/pds.billing", "digest", "o")))

	got, err := db.SixtaSchedule().ReadTimes(t.Context(), admin.TeamID, "digest")

	require.NoError(t, err)
	require.Len(t, got, 1, "the Team's digest reads and nothing of another Team or kind")
	assert.True(t, digest.ReadAt.Equal(got["spoke-a/pds.orders"]))
}

func TestSixtaScheduleBeforeTheDatabaseConnectsSaysSo(t *testing.T) {
	_, err := (*store.Lazy)(nil).SixtaSchedule().EnabledTeams(t.Context())

	assert.ErrorIs(t, err, store.ErrNotConnected)
}
