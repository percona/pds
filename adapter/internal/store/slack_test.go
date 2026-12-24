package store_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/percona/pds/adapter/internal/store"
)

func TestClaimingAWorkspaceRoutesItToTheOrganization(t *testing.T) {
	db := openLive(t)
	slack := db.Slack()
	org := organizationOf(t, db, nextTeam(t, db))

	require.NoError(t, slack.ClaimWorkspace(t.Context(), "T0AAAA1", org))

	got, err := slack.WorkspaceOrganization(t.Context(), "T0AAAA1")
	require.NoError(t, err)
	assert.Equal(t, org, got)

	workspace, err := slack.OrganizationWorkspace(t.Context(), org)
	require.NoError(t, err)
	assert.Equal(t, "T0AAAA1", workspace)
}

func TestClaimingAWorkspaceTwiceForOneOrganizationIsFine(t *testing.T) {
	db := openLive(t)
	org := organizationOf(t, db, nextTeam(t, db))

	require.NoError(t, db.Slack().ClaimWorkspace(t.Context(), "T0BBBB1", org))
	require.NoError(t, db.Slack().ClaimWorkspace(t.Context(), "T0BBBB1", org))
}

func TestAnotherOrganizationCannotClaimAConnectedWorkspace(t *testing.T) {
	db := openLive(t)
	first := organizationOf(t, db, nextTeam(t, db))
	second := organizationOf(t, db, nextTeam(t, db))

	require.NoError(t, db.Slack().ClaimWorkspace(t.Context(), "T0CCCC1", first))

	err := db.Slack().ClaimWorkspace(t.Context(), "T0CCCC1", second)
	require.ErrorIs(t, err, store.ErrSlackWorkspaceTaken)

	got, err := db.Slack().WorkspaceOrganization(t.Context(), "T0CCCC1")
	require.NoError(t, err)
	assert.Equal(t, first, got)
}

func TestAnOrganizationHoldsOneWorkspace(t *testing.T) {
	db := openLive(t)
	org := organizationOf(t, db, nextTeam(t, db))

	require.NoError(t, db.Slack().ClaimWorkspace(t.Context(), "T0DDDD1", org))

	err := db.Slack().ClaimWorkspace(t.Context(), "T0DDDD2", org)
	require.ErrorIs(t, err, store.ErrSlackOrganizationConnected)
}

func TestAnUnknownWorkspaceHasNoOrganization(t *testing.T) {
	db := openLive(t)

	_, err := db.Slack().WorkspaceOrganization(t.Context(), "T0NOPE1")
	require.ErrorIs(t, err, store.ErrSlackWorkspaceUnknown)

	_, err = db.Slack().OrganizationWorkspace(t.Context(), 987654321)
	require.ErrorIs(t, err, store.ErrSlackWorkspaceUnknown)
}

func TestReleasingAWorkspaceDeletesItsLookupEntry(t *testing.T) {
	db := openLive(t)
	org := organizationOf(t, db, nextTeam(t, db))
	require.NoError(t, db.Slack().ClaimWorkspace(t.Context(), "T0EEEE1", org))

	require.NoError(t, db.Slack().ReleaseWorkspace(t.Context(), org))

	_, err := db.Slack().WorkspaceOrganization(t.Context(), "T0EEEE1")
	require.ErrorIs(t, err, store.ErrSlackWorkspaceUnknown)
	require.NoError(t, db.Slack().ReleaseWorkspace(t.Context(), org), "releasing nothing is not an error")
}

func TestReleasingOneOrganizationLeavesAnotherConnected(t *testing.T) {
	db := openLive(t)
	first := organizationOf(t, db, nextTeam(t, db))
	second := organizationOf(t, db, nextTeam(t, db))
	require.NoError(t, db.Slack().ClaimWorkspace(t.Context(), "T0FFFF1", first))
	require.NoError(t, db.Slack().ClaimWorkspace(t.Context(), "T0FFFF2", second))

	require.NoError(t, db.Slack().ReleaseWorkspace(t.Context(), first))

	got, err := db.Slack().WorkspaceOrganization(t.Context(), "T0FFFF2")
	require.NoError(t, err)
	assert.Equal(t, second, got)
}

func slackState(org uint, ttl time.Duration) store.SlackInstallState {
	return store.SlackInstallState{
		Hash: "state-hash", SessionHash: "session-hash", UserID: 7, OrganizationID: org,
		ExpiresAt: time.Now().Add(ttl),
	}
}

func TestAnInstallStateIsSpentByItsFirstUse(t *testing.T) {
	db := openLive(t)
	state := slackState(41, time.Minute)
	state.Hash = nextLogin(t)
	require.NoError(t, db.Slack().SaveInstallState(t.Context(), state))

	got, err := db.Slack().SpendInstallState(t.Context(), state.Hash, time.Now())
	require.NoError(t, err)
	assert.Equal(t, uint(7), got.UserID)
	assert.Equal(t, uint(41), got.OrganizationID)
	assert.Equal(t, "session-hash", got.SessionHash)

	_, err = db.Slack().SpendInstallState(t.Context(), state.Hash, time.Now())
	require.ErrorIs(t, err, store.ErrSlackStateUnknown)
}

func TestAnExpiredInstallStateIsRefusedAndRemoved(t *testing.T) {
	db := openLive(t)
	state := slackState(41, time.Minute)
	state.Hash = nextLogin(t)
	require.NoError(t, db.Slack().SaveInstallState(t.Context(), state))

	_, err := db.Slack().SpendInstallState(t.Context(), state.Hash, time.Now().Add(2*time.Minute))
	require.ErrorIs(t, err, store.ErrSlackStateUnknown)

	_, err = db.Slack().SpendInstallState(t.Context(), state.Hash, time.Now())
	require.ErrorIs(t, err, store.ErrSlackStateUnknown, "the expired row is gone, not waiting")
}

func TestSavingAnInstallStateSweepsTheExpiredOnes(t *testing.T) {
	db := openLive(t)
	stale := slackState(41, -time.Hour)
	stale.Hash = nextLogin(t)
	require.NoError(t, db.Slack().SaveInstallState(t.Context(), stale))

	fresh := slackState(41, time.Minute)
	fresh.Hash = nextLogin(t)
	require.NoError(t, db.Slack().SaveInstallState(t.Context(), fresh))

	var left int64
	require.NoError(t, db.Gorm().WithContext(t.Context()).Model(&store.SlackInstallState{}).
		Where("hash = ?", stale.Hash).Count(&left).Error)
	assert.Zero(t, left)
}

func TestTheSlackConnectionIsStoredSealed(t *testing.T) {
	db := openLive(t)
	cipher, err := store.NewCipher(testKey(42))
	require.NoError(t, err)
	hub := db.Hub(nextTeam(t, db), cipher)
	ctx := t.Context()

	require.NoError(t, hub.SaveConnection(ctx, "pds-slack", map[string]string{
		"bot_token": "xoxb-secret-token", "refresh_token": "xoxe-secret-refresh", "workspace_id": "T0GGGG1",
	}))

	got, err := hub.Connection(ctx, "pds-slack")
	require.NoError(t, err)
	assert.Equal(t, "xoxb-secret-token", got["bot_token"])
	assert.Equal(t, "xoxe-secret-refresh", got["refresh_token"])

	var rows []store.HubConnection
	require.NoError(t, db.Gorm().WithContext(ctx).Where("name = ?", "pds-slack").Find(&rows).Error)
	require.NotEmpty(t, rows)
	for _, row := range rows {
		assert.NotContains(t, row.Sealed, "xoxb-secret-token")
		assert.NotContains(t, row.Sealed, "xoxe-secret-refresh")
	}
}

func TestAMappingKeepsItsChannelAndEvents(t *testing.T) {
	db := openLive(t)
	team := nextTeam(t, db)
	org := organizationOf(t, db, team)

	saved, err := db.Slack().SaveMapping(t.Context(), store.ChannelMapping{
		OrganizationID: org, TeamID: team, ChannelRef: "C0AAAA1", ChannelName: "db-alerts", Private: true,
		EventTypes: []string{"alert_critical", "backup_failed"},
	})
	require.NoError(t, err)
	assert.NotZero(t, saved.ID)

	got, err := db.Slack().Mappings(t.Context(), org)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, team, got[0].TeamID)
	assert.Equal(t, "C0AAAA1", got[0].ChannelRef)
	assert.Equal(t, "db-alerts", got[0].ChannelName)
	assert.True(t, got[0].Private)
	assert.Equal(t, []string{"alert_critical", "backup_failed"}, got[0].EventTypes)
}

func TestSavingAMappingAgainReplacesTheTeamsChannel(t *testing.T) {
	db := openLive(t)
	team := nextTeam(t, db)
	org := organizationOf(t, db, team)
	first := store.ChannelMapping{OrganizationID: org, TeamID: team, ChannelRef: "C0BBBB1", ChannelName: "one", EventTypes: []string{"alert_critical"}}
	_, err := db.Slack().SaveMapping(t.Context(), first)
	require.NoError(t, err)

	first.ChannelRef, first.ChannelName, first.EventTypes = "C0BBBB2", "two", []string{"restore_failed"}
	_, err = db.Slack().SaveMapping(t.Context(), first)
	require.NoError(t, err)

	got, err := db.Slack().Mappings(t.Context(), org)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "C0BBBB2", got[0].ChannelRef)
	assert.Equal(t, []string{"restore_failed"}, got[0].EventTypes)
}

func TestMappingsAreReadPerOrganization(t *testing.T) {
	db := openLive(t)
	mine, other := nextTeam(t, db), nextTeam(t, db)
	_, err := db.Slack().SaveMapping(t.Context(), store.ChannelMapping{
		OrganizationID: organizationOf(t, db, other), TeamID: other, ChannelRef: "C0CCCC1", EventTypes: []string{"alert_critical"},
	})
	require.NoError(t, err)

	got, err := db.Slack().Mappings(t.Context(), organizationOf(t, db, mine))
	require.NoError(t, err)
	assert.Empty(t, got)
}

func TestDeletingAMappingNamesWhatItRemoved(t *testing.T) {
	db := openLive(t)
	team := nextTeam(t, db)
	org := organizationOf(t, db, team)
	_, err := db.Slack().SaveMapping(t.Context(), store.ChannelMapping{OrganizationID: org, TeamID: team, ChannelRef: "C0DDDD1", ChannelName: "gone", EventTypes: []string{"alert_critical"}})
	require.NoError(t, err)

	removed, err := db.Slack().DeleteMapping(t.Context(), org, team)
	require.NoError(t, err)
	assert.Equal(t, "gone", removed.ChannelName)

	_, err = db.Slack().DeleteMapping(t.Context(), org, team)
	require.ErrorIs(t, err, store.ErrMappingUnknown)
}

func TestReleasingAWorkspaceDeletesItsMappings(t *testing.T) {
	db := openLive(t)
	team := nextTeam(t, db)
	org := organizationOf(t, db, team)
	require.NoError(t, db.Slack().ClaimWorkspace(t.Context(), "T0FFFF1", org))
	_, err := db.Slack().SaveMapping(t.Context(), store.ChannelMapping{OrganizationID: org, TeamID: team, ChannelRef: "C0EEEE1", EventTypes: []string{"alert_critical"}})
	require.NoError(t, err)

	require.NoError(t, db.Slack().ReleaseWorkspace(t.Context(), org))

	got, err := db.Slack().Mappings(t.Context(), org)
	require.NoError(t, err)
	assert.Empty(t, got)
}

func TestDeletingATeamDeletesItsMapping(t *testing.T) {
	db := openLive(t)
	team := nextTeam(t, db)
	org := organizationOf(t, db, team)
	_, err := db.Slack().SaveMapping(t.Context(), store.ChannelMapping{OrganizationID: org, TeamID: team, ChannelRef: "C0GGGG1", EventTypes: []string{"alert_critical"}})
	require.NoError(t, err)

	require.NoError(t, db.Identity().DeleteTeam(t.Context(), org, "default"))

	got, err := db.Slack().Mappings(t.Context(), org)
	require.NoError(t, err)
	assert.Empty(t, got)
}
