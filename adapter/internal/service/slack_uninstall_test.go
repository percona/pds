package service_test

import (
	"context"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/percona/pds/adapter/internal/auth"
	"github.com/percona/pds/adapter/internal/service"
	"github.com/percona/pds/adapter/internal/store"
)

type fakeSlackTeams struct{ teams map[uint][]store.Team }

func (f fakeSlackTeams) Teams(_ context.Context, organization uint) ([]store.Team, error) {
	return f.teams[organization], nil
}

// teamSpy remembers the Team each activity entry was recorded under.
type teamSpy struct {
	mu      sync.Mutex
	events  []service.ActivityEvent
	teamIDs []uint
}

func (s *teamSpy) Record(ctx context.Context, e service.ActivityEvent) {
	s.mu.Lock()
	defer s.mu.Unlock()

	team, _ := auth.TeamFromContext(ctx)
	s.events = append(s.events, e)
	s.teamIDs = append(s.teamIDs, team)
}

func disconnects(events []service.ActivityEvent) []service.ActivityEvent {
	var out []service.ActivityEvent
	for _, e := range events {
		if e.Action == service.ActionSlackDisconnect {
			out = append(out, e)
		}
	}

	return out
}

func TestUninstallRemovesTheConnectionLikeADisconnect(t *testing.T) {
	w := connectedSlack(t)

	require.NoError(t, w.svc.Uninstalled(context.Background(), "T0ACME"))

	_, err := w.workspaces.WorkspaceOrganization(context.Background(), "T0ACME")
	assert.ErrorIs(t, err, store.ErrSlackWorkspaceUnknown)
	_, err = w.secrets.GetSecret(context.Background(), "pds", "pds-slack")
	assert.Error(t, err, "the sealed connection is deleted")
	assert.Empty(t, w.api.revoked, "Slack already withdrew the token")
	removed := disconnects(w.events.all())
	require.Len(t, removed, 1)
	assert.Equal(t, service.ActorSystem, removed[0].Actor)
	assert.Equal(t, "Acme", removed[0].Detail)
}

func TestTheSecondUninstallNoticeDoesNothing(t *testing.T) {
	w := connectedSlack(t)

	require.NoError(t, w.svc.Uninstalled(context.Background(), "T0ACME"))
	require.NoError(t, w.svc.Uninstalled(context.Background(), "T0ACME"))

	assert.Len(t, disconnects(w.events.all()), 1)
}

func TestTwoUninstallNoticesAtOnceCleanUpOnce(t *testing.T) {
	w := connectedSlack(t)
	w.svc = service.NewSlackConnection(&lockedSecrets{inner: w.secrets}, w.workspaces, w.api, service.SlackOptions{
		ClientID: "111.222", ClientSecret: "client-secret", PublicURL: "https://pds.example/",
	}, service.WithSlackRecorder(w.events))

	var group sync.WaitGroup
	for range 2 {
		group.Add(1)
		go func() {
			defer group.Done()
			assert.NoError(t, w.svc.Uninstalled(context.Background(), "T0ACME"))
		}()
	}
	group.Wait()

	assert.Len(t, disconnects(w.events.all()), 1)
}

func TestUninstallOfAWorkspaceNobodyConnectedDoesNothing(t *testing.T) {
	w := connectedSlack(t)

	require.NoError(t, w.svc.Uninstalled(context.Background(), "T0OTHER"))

	assert.Empty(t, disconnects(w.events.all()))
	_, err := w.workspaces.WorkspaceOrganization(context.Background(), "T0ACME")
	assert.NoError(t, err)
}

func TestWorkFromSlackActsInTheOrganizationsOldestTeam(t *testing.T) {
	w := connectedSlack(t)
	spy := &teamSpy{}
	w.svc = service.NewSlackConnection(w.secrets, w.workspaces, w.api, service.SlackOptions{
		ClientID: "111.222", ClientSecret: "client-secret", PublicURL: "https://pds.example/",
	}, service.WithSlackRecorder(spy), service.WithSlackTeams(fakeSlackTeams{teams: map[uint][]store.Team{
		1: {{ID: 31, OrganizationID: 1, Name: "Payments"}, {ID: 32, OrganizationID: 1, Name: "Analytics"}},
	}}))

	require.NoError(t, w.svc.Uninstalled(context.Background(), "T0ACME"))

	require.Len(t, spy.events, 1)
	assert.Equal(t, uint(31), spy.teamIDs[0])
}

func TestKnownAcceptsOnlyTheInstalledWorkspaceAndApp(t *testing.T) {
	w := connectedSlack(t)
	ctx := context.Background()

	assert.NoError(t, w.svc.Known(ctx, "T0ACME", "A0APP"))
	assert.ErrorIs(t, w.svc.Known(ctx, "T0ACME", "A0OTHER"), service.ErrSlackNotConnected)
	assert.ErrorIs(t, w.svc.Known(ctx, "T0ACME", ""), service.ErrSlackNotConnected)
	assert.ErrorIs(t, w.svc.Known(ctx, "T0OTHER", "A0APP"), service.ErrSlackNotConnected)
}

func TestUninstallRevokesEverySlackSessionOfTheOrganization(t *testing.T) {
	w := connectedSlack(t)

	require.NoError(t, w.svc.Uninstalled(context.Background(), "T0ACME"))

	assert.Equal(t, []uint{1}, w.sessions.deleted)
}
