package service_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	slackclient "github.com/percona/pds/adapter/internal/client/slack"
	"github.com/percona/pds/adapter/internal/service"
	"github.com/percona/pds/adapter/internal/store"
)

func (f *fakeWorkspaces) SaveMapping(_ context.Context, m store.ChannelMapping) (store.ChannelMapping, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.mappings == nil {
		f.mappings = map[uint]store.ChannelMapping{}
	}
	f.mappings[m.TeamID] = m

	return m, nil
}

func (f *fakeWorkspaces) Mappings(_ context.Context, org uint) ([]store.ChannelMapping, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	var out []store.ChannelMapping
	for _, m := range f.mappings {
		if m.OrganizationID == org {
			out = append(out, m)
		}
	}
	slices.SortFunc(out, func(a, b store.ChannelMapping) int { return int(a.TeamID) - int(b.TeamID) })

	return out, nil
}

func (f *fakeWorkspaces) DeleteMapping(_ context.Context, org, team uint) (store.ChannelMapping, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	m, ok := f.mappings[team]
	if !ok || m.OrganizationID != org {
		return store.ChannelMapping{}, store.ErrMappingUnknown
	}
	delete(f.mappings, team)

	return m, nil
}

func (f *fakeSlackAPI) Channels(_ context.Context, token string) ([]slackclient.Channel, error) {
	f.channelTokens = append(f.channelTokens, token)

	return f.channels, f.channelsErr
}

type fakeTeams map[uint][]store.Team

func (f fakeTeams) Teams(_ context.Context, org uint) ([]store.Team, error) { return f[org], nil }

// channelWorld is a connected workspace with two Teams, and a bot that is in
// two channels.
func channelWorld(t *testing.T) *slackWorld {
	t.Helper()

	w := newSlackWorld(t)
	w.api.channels = []slackclient.Channel{{ID: "C0ALERTS", Name: "alerts"}, {ID: "G0OPS", Name: "ops", Private: true}}
	w.teams = fakeTeams{
		1: {{ID: 11, OrganizationID: 1, Name: "payments"}, {ID: 12, OrganizationID: 1, Name: "search"}},
		2: {{ID: 21, OrganizationID: 2, Name: "other"}},
	}
	w.svc = service.NewSlackConnection(w.secrets, w.workspaces, w.api, service.SlackOptions{
		ClientID: "111.222", ClientSecret: "client-secret", PublicURL: "https://pds.example", Now: func() time.Time { return w.now },
	}, service.WithSlackRecorder(w.events), service.WithSlackTeams(w.teams))
	require.NoError(t, install(t, w, slackAdmin(1, 7)))
	w.events.events = nil

	return w
}

var standardEvents = []string{"alert_critical", "backup_failed", "stopped_reporting"}

func TestThePickerListsTheChannelsTheAppWasInvitedTo(t *testing.T) {
	w := channelWorld(t)

	got, err := w.svc.Channels(slackAdmin(1, 7))

	require.NoError(t, err)
	assert.Equal(t, []service.SlackChannel{{ID: "C0ALERTS", Name: "alerts"}, {ID: "G0OPS", Name: "ops", Private: true}}, got)
	assert.Equal(t, []string{slackBotTok}, w.api.channelTokens)
}

func TestOnlyAnAdminReadsChannelsAndMappings(t *testing.T) {
	w := channelWorld(t)
	member := slackMember(1, 8)

	_, err := w.svc.Channels(member)
	require.ErrorIs(t, err, service.ErrSlackForbidden)
	_, err = w.svc.Mappings(member)
	require.ErrorIs(t, err, service.ErrSlackForbidden)
	err = w.svc.MapTeam(member, service.SlackMapInput{TeamID: 11, ChannelID: "C0ALERTS", Events: standardEvents})
	require.ErrorIs(t, err, service.ErrSlackForbidden)
	err = w.svc.UnmapTeam(member, 11)
	require.ErrorIs(t, err, service.ErrSlackForbidden)
}

func TestChannelsNeedAConnection(t *testing.T) {
	w := newSlackWorld(t, func(o *service.SlackOptions) { o.PublicURL = "https://pds.example" })
	w.svc = service.NewSlackConnection(w.secrets, w.workspaces, w.api, service.SlackOptions{
		ClientID: "111.222", ClientSecret: "client-secret", PublicURL: "https://pds.example",
	}, service.WithSlackTeams(fakeTeams{}))

	_, err := w.svc.Channels(slackAdmin(1, 7))

	require.ErrorIs(t, err, service.ErrSlackNotConnected)
}

func TestAMappingSendsATeamsEventsToAChannelAndIsRecorded(t *testing.T) {
	w := channelWorld(t)

	require.NoError(t, w.svc.MapTeam(slackAdmin(1, 7), service.SlackMapInput{TeamID: 11, ChannelID: "G0OPS", Events: []string{"alert_critical", "backup_failed"}}))

	view, err := w.svc.Mappings(slackAdmin(1, 7))
	require.NoError(t, err)
	assert.Equal(t, []service.SlackTeamMapping{
		{TeamID: 11, TeamName: "payments", ChannelID: "G0OPS", ChannelName: "ops", Private: true, Events: []string{"alert_critical", "backup_failed"}},
		{TeamID: 12, TeamName: "search"},
	}, view.Teams)

	events := w.events.all()
	require.Len(t, events, 1)
	assert.Equal(t, service.ActionSlackChannelMap, events[0].Action)
	assert.Equal(t, "payments: #ops", events[0].Detail)
}

func TestANewMappingStartsWithTheStandardEventsAndNoWarnings(t *testing.T) {
	w := channelWorld(t)

	view, err := w.svc.Mappings(slackAdmin(1, 7))

	require.NoError(t, err)
	assert.Equal(t, standardEvents, view.DefaultEvents)
	assert.NotContains(t, view.DefaultEvents, "alert_warning")
	assert.Contains(t, view.Events, "alert_warning")
}

func TestAChannelTheAppIsNotInCannotBeMapped(t *testing.T) {
	w := channelWorld(t)

	err := w.svc.MapTeam(slackAdmin(1, 7), service.SlackMapInput{TeamID: 11, ChannelID: "C0NOTHERE", Events: standardEvents})

	require.ErrorIs(t, err, service.ErrSlackChannelNotInvited)
	assert.Empty(t, w.events.all())
}

func TestATeamOfAnotherOrganizationCannotBeMapped(t *testing.T) {
	w := channelWorld(t)

	err := w.svc.MapTeam(slackAdmin(1, 7), service.SlackMapInput{TeamID: 21, ChannelID: "C0ALERTS", Events: standardEvents})

	require.ErrorIs(t, err, service.ErrSlackTeamUnknown)
}

func TestAMappingNeedsKnownEvents(t *testing.T) {
	w := channelWorld(t)

	for _, events := range [][]string{nil, {"alert_critical", "nonsense"}} {
		err := w.svc.MapTeam(slackAdmin(1, 7), service.SlackMapInput{TeamID: 11, ChannelID: "C0ALERTS", Events: events})
		require.ErrorIs(t, err, service.ErrSlackEvents, "%v", events)
	}
}

func TestAMappingCannotAskForFailedRestoresWhileNothingReportsThem(t *testing.T) {
	w := channelWorld(t)

	err := w.svc.MapTeam(slackAdmin(1, 7), service.SlackMapInput{TeamID: 11, ChannelID: "C0ALERTS", Events: []string{"alert_critical", "restore_failed"}})

	require.ErrorIs(t, err, service.ErrSlackRestoreEvent)
}

func TestTwoTeamsShareAChannelOnlyAfterTheAdminConfirms(t *testing.T) {
	w := channelWorld(t)
	admin := slackAdmin(1, 7)
	require.NoError(t, w.svc.MapTeam(admin, service.SlackMapInput{TeamID: 11, ChannelID: "C0ALERTS", Events: standardEvents}))

	err := w.svc.MapTeam(admin, service.SlackMapInput{TeamID: 12, ChannelID: "C0ALERTS", Events: standardEvents})
	require.ErrorIs(t, err, service.ErrSlackChannelShared)

	err = w.svc.MapTeam(admin, service.SlackMapInput{TeamID: 12, ChannelID: "C0ALERTS", Events: standardEvents, ConfirmShared: true})
	require.NoError(t, err)
}

func TestAMappingAgainToItsOwnChannelNeedsNoConfirmation(t *testing.T) {
	w := channelWorld(t)
	admin := slackAdmin(1, 7)
	require.NoError(t, w.svc.MapTeam(admin, service.SlackMapInput{TeamID: 11, ChannelID: "C0ALERTS", Events: standardEvents}))

	err := w.svc.MapTeam(admin, service.SlackMapInput{TeamID: 11, ChannelID: "C0ALERTS", Events: []string{"alert_critical", "alert_warning"}})

	require.NoError(t, err)
	view, err := w.svc.Mappings(admin)
	require.NoError(t, err)
	assert.Equal(t, []string{"alert_critical", "alert_warning"}, view.Teams[0].Events)
}

func TestUnmappingATeamIsRecorded(t *testing.T) {
	w := channelWorld(t)
	admin := slackAdmin(1, 7)
	require.NoError(t, w.svc.MapTeam(admin, service.SlackMapInput{TeamID: 11, ChannelID: "C0ALERTS", Events: standardEvents}))
	w.events.events = nil

	require.NoError(t, w.svc.UnmapTeam(admin, 11))

	view, err := w.svc.Mappings(admin)
	require.NoError(t, err)
	assert.Empty(t, view.Teams[0].ChannelID)
	events := w.events.all()
	require.Len(t, events, 1)
	assert.Equal(t, service.ActionSlackChannelUnmap, events[0].Action)
	assert.Equal(t, "payments: #alerts", events[0].Detail)

	require.ErrorIs(t, w.svc.UnmapTeam(admin, 11), service.ErrSlackNotMapped)
}

func TestSlackRefusingTheChannelListIsADownstreamFailure(t *testing.T) {
	w := channelWorld(t)
	w.api.channelsErr = assert.AnError

	_, err := w.svc.Channels(slackAdmin(1, 7))

	require.ErrorIs(t, err, service.ErrSlackChannels)
}
