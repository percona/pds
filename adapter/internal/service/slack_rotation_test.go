package service_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	slackclient "github.com/percona/pds/adapter/internal/client/slack"
	"github.com/percona/pds/adapter/internal/service"
)

const (
	rotatedBot     = "xoxb-rotated-bot-token"
	rotatedRefresh = "xoxe-rotated-refresh-token"
)

// lockedSecrets lets several callers share the in-memory secret store.
type lockedSecrets struct {
	mu    sync.Mutex
	inner *fakeStore
}

func (l *lockedSecrets) GetSecret(ctx context.Context, namespace, name string) (map[string]string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	return l.inner.GetSecret(ctx, namespace, name)
}

func (l *lockedSecrets) PutSecret(ctx context.Context, namespace, name string, values map[string]string) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	return l.inner.PutSecret(ctx, namespace, name, values)
}

func (l *lockedSecrets) DeleteSecret(ctx context.Context, namespace, name string) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	return l.inner.DeleteSecret(ctx, namespace, name)
}

func (l *lockedSecrets) DeleteSecretKeys(ctx context.Context, namespace, name string, keys []string) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	return l.inner.DeleteSecretKeys(ctx, namespace, name, keys)
}

// connectedSlack returns a world with the workspace connected by org 1.
func connectedSlack(t *testing.T) *slackWorld {
	t.Helper()

	w := newSlackWorld(t)
	w.api.rotation = slackclient.Rotation{BotToken: rotatedBot, RefreshToken: rotatedRefresh, ExpiresIn: 43200}
	require.NoError(t, install(t, w, slackAdmin(1, 7)))

	return w
}

func (w *slackWorld) secret(t *testing.T) map[string]string {
	t.Helper()

	values, err := w.secrets.GetSecret(context.Background(), "pds", "pds-slack")
	require.NoError(t, err)

	return values
}

func TestAccessTokenIsTheStoredTokenWhileItIsFresh(t *testing.T) {
	w := connectedSlack(t)
	w.now = w.now.Add(6 * time.Hour)

	token, err := w.svc.AccessToken(context.Background(), 1)

	require.NoError(t, err)
	assert.Equal(t, slackBotTok, token)
	assert.Empty(t, w.api.refreshCalls())
}

func TestAccessTokenRefreshesNearExpiryAndKeepsTheNewPair(t *testing.T) {
	w := connectedSlack(t)
	w.now = w.now.Add(12*time.Hour - 10*time.Minute)

	token, err := w.svc.AccessToken(context.Background(), 1)

	require.NoError(t, err)
	assert.Equal(t, rotatedBot, token)
	assert.Equal(t, []string{slackRefresh}, w.api.refreshCalls())
	saved := w.secret(t)
	assert.Equal(t, rotatedBot, saved["bot_token"])
	assert.Equal(t, rotatedRefresh, saved["refresh_token"])
	assert.Equal(t, w.now.Add(43200*time.Second).Format(time.RFC3339), saved["expires_at"])
	assert.Equal(t, "Acme", saved["workspace_name"], "a refresh keeps the rest of the connection")
}

func TestSimultaneousRefreshesRunOnceForAWorkspace(t *testing.T) {
	w := connectedSlack(t)
	w.svc = service.NewSlackConnection(&lockedSecrets{inner: w.secrets}, w.workspaces, w.api, service.SlackOptions{
		ClientID: "111.222", ClientSecret: "client-secret", PublicURL: "https://pds.example/",
		Now: func() time.Time { return w.now },
	}, service.WithSlackRecorder(w.events))
	w.now = w.now.Add(12*time.Hour - time.Minute)

	var group sync.WaitGroup
	tokens := make([]string, 8)
	for i := range tokens {
		group.Add(1)
		go func() {
			defer group.Done()
			tokens[i], _ = w.svc.AccessToken(context.Background(), 1)
		}()
	}
	group.Wait()

	assert.Len(t, w.api.refreshCalls(), 1, "a refresh token works once, so a second call would break the connection")
	for _, token := range tokens {
		assert.Equal(t, rotatedBot, token)
	}
}

func TestAccessTokenIsNotReturnedWhenTheNewPairCannotBeSaved(t *testing.T) {
	w := connectedSlack(t)
	w.now = w.now.Add(12*time.Hour - time.Minute)
	w.secrets.putErr = errors.New("database is down")

	token, err := w.svc.AccessToken(context.Background(), 1)

	require.Error(t, err)
	assert.Empty(t, token)
}

func TestARefusedRefreshMarksTheConnectionBrokenOnce(t *testing.T) {
	w := connectedSlack(t)
	w.now = w.now.Add(12*time.Hour - time.Minute)
	w.api.refreshErr = errors.Join(errors.New("invalid_refresh_token"), slackclient.ErrRefused)

	_, err := w.svc.AccessToken(context.Background(), 1)
	require.ErrorIs(t, err, service.ErrSlackBroken)
	_, again := w.svc.AccessToken(context.Background(), 1)
	require.ErrorIs(t, again, service.ErrSlackBroken)

	assert.Len(t, w.api.refreshCalls(), 1, "a broken connection is not asked again")
	broken := 0
	for _, event := range w.events.all() {
		if event.Action == service.ActionSlackBroken {
			broken++
			assert.Equal(t, service.ActorSystem, event.Actor)
			assert.Equal(t, "Acme", event.Detail)
			assert.Equal(t, service.OutcomeFailed, event.Outcome)
		}
	}
	assert.Equal(t, 1, broken)
	status, err := w.svc.Status(slackAdmin(1, 7))
	require.NoError(t, err)
	assert.True(t, status.Connected)
	assert.True(t, status.Broken)
}

func TestARefusedRefreshAnotherReplicaAlreadyRotatedUsesTheStoredToken(t *testing.T) {
	w := connectedSlack(t)
	w.now = w.now.Add(12*time.Hour - time.Minute)
	w.api.refreshErr = errors.Join(errors.New("invalid_refresh_token"), slackclient.ErrRefused)
	w.api.onRefused = func() {
		values := w.secret(t)
		values["bot_token"], values["refresh_token"] = "xoxb-other-replica", "xoxe-other-replica"
		values["expires_at"] = w.now.Add(12 * time.Hour).Format(time.RFC3339)
		require.NoError(t, w.secrets.PutSecret(context.Background(), "pds", "pds-slack", values))
	}

	token, err := w.svc.AccessToken(context.Background(), 1)

	require.NoError(t, err)
	assert.Equal(t, "xoxb-other-replica", token)
	status, err := w.svc.Status(slackAdmin(1, 7))
	require.NoError(t, err)
	assert.False(t, status.Broken)
}

func TestARefreshThatDidNotReachSlackDoesNotBreakTheConnection(t *testing.T) {
	w := connectedSlack(t)
	w.now = w.now.Add(12*time.Hour - time.Minute)
	w.api.refreshErr = errors.New("slack: oauth.v2.access answered 502")

	_, err := w.svc.AccessToken(context.Background(), 1)

	require.Error(t, err)
	assert.NotErrorIs(t, err, service.ErrSlackBroken)
	status, statusErr := w.svc.Status(slackAdmin(1, 7))
	require.NoError(t, statusErr)
	assert.False(t, status.Broken)
}

func TestReconnectingTheSameWorkspaceClearsBrokenAndKeepsTheLookup(t *testing.T) {
	w := connectedSlack(t)
	w.now = w.now.Add(12*time.Hour - time.Minute)
	w.api.refreshErr = errors.Join(errors.New("invalid_refresh_token"), slackclient.ErrRefused)
	_, _ = w.svc.AccessToken(context.Background(), 1)

	require.NoError(t, install(t, w, slackAdmin(1, 7)))

	status, err := w.svc.Status(slackAdmin(1, 7))
	require.NoError(t, err)
	assert.True(t, status.Connected)
	assert.False(t, status.Broken)
	org, err := w.workspaces.WorkspaceOrganization(context.Background(), "T0ACME")
	require.NoError(t, err)
	assert.Equal(t, uint(1), org)
}

func TestAccessTokenWithoutAConnectionSaysSo(t *testing.T) {
	w := newSlackWorld(t)

	_, err := w.svc.AccessToken(context.Background(), 1)

	assert.ErrorIs(t, err, service.ErrSlackNotConnected)
}
