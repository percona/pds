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
