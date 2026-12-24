package store_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/percona/pds/adapter/internal/store"
)

func notificationFor(org, team uint, fingerprint string) store.ChatNotification {
	return store.ChatNotification{
		OrganizationID: org, TeamID: team, Kind: store.NotificationAlert, Environment: "prod",
		Fingerprint: fingerprint, ChannelRef: "C0AAAA1", MessageRef: "1700000000.000100",
		BurstGroup: "C0AAAA1/1700000000.000100", State: store.NotificationFiring, Severity: "critical", Title: "Database node is down",
		StartedAt: time.Date(2026, 1, 2, 3, 4, 0, 0, time.UTC),
	}
}

func TestANotificationIsFoundAgainByItsTeam(t *testing.T) {
	db := openLive(t)
	team := nextTeam(t, db)
	org := organizationOf(t, db, team)

	saved, err := db.Notifications().Save(t.Context(), notificationFor(org, team, "prod/abc"))
	require.NoError(t, err)
	assert.NotZero(t, saved.ID)

	got, err := db.Notifications().ForTeam(t.Context(), team)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "prod/abc", got[0].Fingerprint)
	assert.Equal(t, "1700000000.000100", got[0].MessageRef)
	assert.Equal(t, "C0AAAA1/1700000000.000100", got[0].BurstGroup)
	assert.Equal(t, time.Date(2026, 1, 2, 3, 4, 0, 0, time.UTC), got[0].StartedAt.UTC())
}

func TestSavingANotificationAgainUpdatesItInPlace(t *testing.T) {
	db := openLive(t)
	team := nextTeam(t, db)
	org := organizationOf(t, db, team)
	saved, err := db.Notifications().Save(t.Context(), notificationFor(org, team, "prod/abc"))
	require.NoError(t, err)

	resolved := time.Date(2026, 1, 2, 3, 14, 0, 0, time.UTC)
	saved.State, saved.ResolvedAt = store.NotificationResolved, &resolved
	_, err = db.Notifications().Save(t.Context(), saved)
	require.NoError(t, err)

	got, err := db.Notifications().ForTeam(t.Context(), team)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, store.NotificationResolved, got[0].State)
	require.NotNil(t, got[0].ResolvedAt)
	assert.Equal(t, resolved, got[0].ResolvedAt.UTC())
}

func TestOneFingerprintHasOneNotificationPerTeam(t *testing.T) {
	db := openLive(t)
	team := nextTeam(t, db)
	org := organizationOf(t, db, team)
	_, err := db.Notifications().Save(t.Context(), notificationFor(org, team, "prod/abc"))
	require.NoError(t, err)

	_, err = db.Notifications().Save(t.Context(), notificationFor(org, team, "prod/abc"))
	require.Error(t, err)
}

func TestNotificationsAreReadPerTeam(t *testing.T) {
	db := openLive(t)
	mine, other := nextTeam(t, db), nextTeam(t, db)
	_, err := db.Notifications().Save(t.Context(), notificationFor(organizationOf(t, db, other), other, "prod/abc"))
	require.NoError(t, err)

	got, err := db.Notifications().ForTeam(t.Context(), mine)
	require.NoError(t, err)
	assert.Empty(t, got)
}

func TestAllMappingsListsEveryOrganizationsChannels(t *testing.T) {
	db := openLive(t)
	first, second := nextTeam(t, db), nextTeam(t, db)
	for _, team := range []uint{first, second} {
		_, err := db.Slack().SaveMapping(t.Context(), store.ChannelMapping{
			OrganizationID: organizationOf(t, db, team), TeamID: team, ChannelRef: "C0EEEE1", EventTypes: []string{"alert_critical"},
		})
		require.NoError(t, err)
	}

	got, err := db.Slack().AllMappings(t.Context())
	require.NoError(t, err)

	var teams []uint
	for _, mapping := range got {
		teams = append(teams, mapping.TeamID)
	}
	assert.Contains(t, teams, first)
	assert.Contains(t, teams, second)
}

func TestUnmappingATeamForgetsItsNotifications(t *testing.T) {
	db := openLive(t)
	team := nextTeam(t, db)
	org := organizationOf(t, db, team)
	_, err := db.Slack().SaveMapping(t.Context(), store.ChannelMapping{OrganizationID: org, TeamID: team, ChannelRef: "C0FFFF1", EventTypes: []string{"alert_critical"}})
	require.NoError(t, err)
	_, err = db.Notifications().Save(t.Context(), notificationFor(org, team, "prod/abc"))
	require.NoError(t, err)

	_, err = db.Slack().DeleteMapping(t.Context(), org, team)
	require.NoError(t, err)

	got, err := db.Notifications().ForTeam(t.Context(), team)
	require.NoError(t, err)
	assert.Empty(t, got)
}

func TestReleasingAWorkspaceForgetsItsNotifications(t *testing.T) {
	db := openLive(t)
	team := nextTeam(t, db)
	org := organizationOf(t, db, team)
	require.NoError(t, db.Slack().ClaimWorkspace(t.Context(), "T0GGGG1", org))
	_, err := db.Notifications().Save(t.Context(), notificationFor(org, team, "prod/abc"))
	require.NoError(t, err)

	require.NoError(t, db.Slack().ReleaseWorkspace(t.Context(), org))

	got, err := db.Notifications().ForTeam(t.Context(), team)
	require.NoError(t, err)
	assert.Empty(t, got)
}
