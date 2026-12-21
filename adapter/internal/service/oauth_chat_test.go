package service_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/percona/pds/adapter/internal/auth"
	"github.com/percona/pds/adapter/internal/oauth"
	"github.com/percona/pds/adapter/internal/service"
	"github.com/percona/pds/adapter/internal/store"
)

// fakeChatWorkspaces says which Organization a Slack workspace is connected to.
type fakeChatWorkspaces map[string]uint

func (f fakeChatWorkspaces) WorkspaceOrganization(_ context.Context, workspaceID string) (uint, error) {
	if organization, ok := f[workspaceID]; ok {
		return organization, nil
	}

	return 0, store.ErrSlackWorkspaceUnknown
}

// linkNotes remembers the links that were announced.
type linkNotes struct {
	mu    sync.Mutex
	links []announced
}

type announced struct {
	link    store.ChatLink
	summary service.ChatLinkSummary
}

func (n *linkNotes) Linked(_ context.Context, link store.ChatLink, summary service.ChatLinkSummary) {
	n.mu.Lock()
	defer n.mu.Unlock()

	n.links = append(n.links, announced{link, summary})
}

func (n *linkNotes) all() []announced {
	n.mu.Lock()
	defer n.mu.Unlock()

	return append([]announced(nil), n.links...)
}

type chatRig struct {
	*oauthRig
	notes  *linkNotes
	events *recordingSpy
	link   store.ChatLink
}

func newChatRig(t *testing.T) *chatRig {
	t.Helper()

	c := &chatRig{notes: &linkNotes{}, events: &recordingSpy{}}
	c.oauthRig = newOAuthRig(t,
		service.WithOAuthChat(fakeChatWorkspaces{"T0ACME": 3, "T0OTHER": 9}, c.notes),
		service.WithOAuthRecorder(c.events))
	c.link = store.ChatLink{
		Workspace: "T0ACME", WorkspaceName: "Acme Slack", User: "U0ANA", UserName: "Ana",
		Email: "ada@example.com", Channel: "D0ANA", Thread: "1700000000.000100",
	}
	ada := c.people.placements[7]
	ada.Email = "ada@example.com"
	c.people.placements[7] = ada

	return c
}

func (c *chatRig) start(t *testing.T) string {
	t.Helper()

	token, err := c.svc.StartChatLink(t.Context(), c.link)
	require.NoError(t, err)

	return token
}

// linked walks a person through the consent page and returns the Slack user's
// caller.
func (c *chatRig) linked(t *testing.T, who auth.Identity, grants oauth.Grants) {
	t.Helper()

	_, err := c.svc.Approve(t.Context(), who, c.start(t), c.consentFor(who, grants))
	require.NoError(t, err)
}

func readOnly() oauth.Grants { return oauth.Grants{Access: auth.AccessRead} }

func TestTheConsentPageNamesTheSlackWorkspaceAndUser(t *testing.T) {
	c := newChatRig(t)

	screen, err := c.svc.ConsentScreen(t.Context(), c.user, c.start(t))
	require.NoError(t, err)

	assert.Equal(t, "Slack", screen.ClientName)
	assert.Equal(t, "slack", screen.ClientKind)
	require.NotNil(t, screen.Chat)
	assert.Equal(t, "Acme Slack", screen.Chat.WorkspaceName)
	assert.Equal(t, "Ana", screen.Chat.UserName)
	require.Len(t, screen.Organizations, 1)
	assert.Equal(t, uint(3), screen.Organizations[0].ID, "only the workspace's own Organization is offered")
	assert.Equal(t, auth.AccessChange, screen.Organizations[0].Access, "delete is never offered")
	assert.False(t, screen.Organizations[0].Passwords)
	assert.False(t, screen.Organizations[0].SQLWrites)
}

func TestLinkingMakesASessionWithNoTokensAndSaysSo(t *testing.T) {
	c := newChatRig(t)

	redirect, err := c.svc.Approve(t.Context(), c.user, c.start(t), c.consentFor(c.user, readOnly()))
	require.NoError(t, err)

	assert.Equal(t, oauthIssuer+"/app/", redirect, "the person lands in the console")
	session := c.rows.OnlySession()
	assert.Equal(t, "slack", session.ClientKind)
	assert.Equal(t, uint(7), session.UserID)
	assert.Equal(t, "T0ACME", session.ChatWorkspace)
	assert.Equal(t, "U0ANA", session.ChatUser)
	assert.Equal(t, "Ana", session.ChatUserName)
	assert.Equal(t, "read", session.Access)
	assert.Equal(t, c.now.Add(30*24*time.Hour), session.ExpiresAt)
	assert.Zero(t, c.rows.TokenCount(), "a Slack session holds no token")

	notes := c.notes.all()
	require.Len(t, notes, 1)
	assert.Equal(t, "Ada", notes[0].summary.Username)
	assert.Equal(t, "payments", notes[0].summary.Team)
	assert.Equal(t, "1700000000.000100", notes[0].link.Thread)

	event := c.events.only(t)
	assert.Equal(t, service.ActionSlackLink, event.Action)
	assert.Equal(t, "Ana", event.Target)
	assert.Contains(t, event.Detail, "Acme Slack")
}

func TestALinkWorksOnceAndOnlyForTenMinutes(t *testing.T) {
	c := newChatRig(t)
	token := c.start(t)
	_, err := c.svc.Approve(t.Context(), c.user, token, c.consentFor(c.user, readOnly()))
	require.NoError(t, err)

	_, err = c.svc.Approve(t.Context(), c.user, token, c.consentFor(c.user, readOnly()))
	assert.ErrorIs(t, err, service.ErrAuthorizationGone, "single use")

	late := c.start(t)
	c.now = c.now.Add(10*time.Minute + time.Second)
	_, err = c.svc.ConsentScreen(t.Context(), c.user, late)
	assert.ErrorIs(t, err, service.ErrAuthorizationGone)
}

func TestASlackSessionNeverGetsPasswordsSQLWritesOrDelete(t *testing.T) {
	c := newChatRig(t)
	c.limits.settings = store.AISettings{Access: "change_delete", Passwords: true, SQLWrites: true}

	for name, grants := range map[string]oauth.Grants{
		"passwords": {Access: auth.AccessRead, Passwords: true},
		"sql":       {Access: auth.AccessRead, SQLWrites: true},
		"delete":    {Access: auth.AccessChangeDelete},
	} {
		_, err := c.svc.Approve(t.Context(), c.user, c.start(t), c.consentFor(c.user, grants))

		require.ErrorIs(t, err, service.ErrConsentGrants, name)
	}
	assert.Zero(t, c.rows.SessionCount())
}

func TestASlackWorkspaceOfAnotherOrganizationIsRefused(t *testing.T) {
	c := newChatRig(t)
	c.link.Workspace = "T0OTHER"

	_, err := c.svc.ConsentScreen(t.Context(), c.user, c.start(t))
	assert.ErrorIs(t, err, service.ErrChatOrganization)

	_, err = c.svc.Approve(t.Context(), c.user, c.start(t), c.consentFor(c.user, readOnly()))
	assert.ErrorIs(t, err, service.ErrChatOrganization)
	assert.Zero(t, c.rows.SessionCount())
}

func TestLinkingIsRefusedWhenBothEmailsAreKnownAndDiffer(t *testing.T) {
	c := newChatRig(t)
	c.link.Email = "someone.else@example.com"

	_, err := c.svc.Approve(t.Context(), c.user, c.start(t), c.consentFor(c.user, readOnly()))

	assert.ErrorIs(t, err, service.ErrChatEmail)
	assert.Zero(t, c.rows.SessionCount())
}

func TestLinkingGoesAheadWhenAnEmailIsUnknownOrTheyMatchIgnoringCase(t *testing.T) {
	for name, emails := range map[string][2]string{
		"slack unknown": {"", "ada@example.com"},
		"pds unknown":   {"ada@example.com", ""},
		"case":          {"ADA@Example.com", "ada@example.com"},
	} {
		c := newChatRig(t)
		c.link.Email = emails[0]
		ada := c.people.placements[7]
		ada.Email = emails[1]
		c.people.placements[7] = ada

		_, err := c.svc.Approve(t.Context(), c.user, c.start(t), c.consentFor(c.user, readOnly()))

		require.NoError(t, err, name)
	}
}

func TestAnAdminPicksTheTeamAndAMemberCannot(t *testing.T) {
	c := newChatRig(t)
	other := service.Consent{OrganizationID: 3, TeamID: 6, Grants: readOnly()}

	_, err := c.svc.Approve(t.Context(), c.user, c.start(t), other)
	assert.ErrorIs(t, err, service.ErrConsentTarget)

	c.link.Email = ""
	_, err = c.svc.Approve(t.Context(), c.admin, c.start(t), other)
	require.NoError(t, err)
	assert.Equal(t, uint(6), c.rows.OnlySession().TeamID)
}

func TestLinkingAgainReplacesTheOldLinkAndRecordsTheUnlink(t *testing.T) {
	c := newChatRig(t)
	c.linked(t, c.user, readOnly())
	first := c.rows.OnlySession()

	c.link.User, c.link.UserName = "U0NEW", "Ana again"
	c.linked(t, c.user, readOnly())

	assert.Equal(t, 1, c.rows.SessionCount())
	assert.NotEqual(t, first.ID, c.rows.OnlySession().ID)
	_, err := c.svc.AuthenticateChat(t.Context(), "T0ACME", "U0ANA")
	assert.ErrorIs(t, err, service.ErrChatNotLinked)

	var actions []string
	for _, e := range c.events.all() {
		actions = append(actions, e.Action+":"+e.Target)
	}
	assert.Equal(t, []string{
		service.ActionSlackLink + ":Ana", service.ActionSlackUnlink + ":Ana", service.ActionSlackLink + ":Ana again",
	}, actions)
}

func TestAMessageRunsAsTheLinkedUserThroughTheChecksOfABearerToken(t *testing.T) {
	c := newChatRig(t)
	c.limits.settings = store.AISettings{Access: "change_delete", Passwords: true, SQLWrites: true}
	c.linked(t, c.user, oauth.Grants{Access: auth.AccessChange})

	caller, err := c.svc.AuthenticateChat(t.Context(), "T0ACME", "U0ANA")

	require.NoError(t, err)
	assert.Equal(t, auth.ClientSlack, caller.Caller.Identity.Client.Kind)
	assert.Equal(t, "slack", caller.ClientKind)
	assert.Equal(t, uint(7), caller.Caller.Identity.Scope.UserID)
	assert.Equal(t, "payments", caller.Caller.Identity.Scope.Team.Name)
	assert.Equal(t, auth.AccessChange, caller.Caller.Access)
	assert.False(t, caller.Passwords)
	assert.False(t, caller.SQLWrites)
}

func TestTheOrganizationsAILimitCapsASlackSessionFromTheNextMessage(t *testing.T) {
	c := newChatRig(t)
	c.linked(t, c.user, oauth.Grants{Access: auth.AccessChange})
	c.limits.settings = store.AISettings{Access: "read"}

	caller, err := c.svc.AuthenticateChat(t.Context(), "T0ACME", "U0ANA")

	require.NoError(t, err)
	assert.Equal(t, auth.AccessRead, caller.Caller.Access)
}

func TestSomeoneWhoNeverLinkedIsNotLinked(t *testing.T) {
	c := newChatRig(t)

	_, err := c.svc.AuthenticateChat(t.Context(), "T0ACME", "U0ANA")

	assert.ErrorIs(t, err, service.ErrChatNotLinked)
}

func TestAFailedCheckDeletesTheSessionAndGivesAReasonToActOn(t *testing.T) {
	cases := map[string]struct {
		break_ func(*chatRig)
		reason service.ChatEndReason
		text   string
	}{
		"lifetime": {func(c *chatRig) { c.now = c.now.Add(30*24*time.Hour + time.Second) }, service.ChatEndExpired,
			"Your PDS connection expired. Connect again."},
		"idle": {func(c *chatRig) { c.now = c.now.Add(7*24*time.Hour + time.Second) }, service.ChatEndExpired,
			"Your PDS connection expired. Connect again."},
		"membership": {func(c *chatRig) { c.people.remove(7) }, service.ChatEndAccess,
			"You no longer have access in PDS. Ask an admin to add you, then connect again."},
		"team": {func(c *chatRig) {
			ada := c.people.placements[7]
			ada.TeamID, ada.TeamName = 6, "search"
			c.people.placements[7] = ada
		}, service.ChatEndTeam,
			"Your team changed. Connect again."},
	}
	for name, tc := range cases {
		c := newChatRig(t)
		c.linked(t, c.user, readOnly())
		tc.break_(c)

		_, err := c.svc.AuthenticateChat(t.Context(), "T0ACME", "U0ANA")

		var ended *service.ChatSessionEnded
		require.ErrorAs(t, err, &ended, name)
		assert.Equal(t, tc.reason, ended.Reason, name)
		assert.Equal(t, tc.text, ended.Message(), name)
		assert.Zero(t, c.rows.SessionCount(), name)
	}
}

func TestUnlinkingDeletesTheSessionAndRecordsWhoDidIt(t *testing.T) {
	c := newChatRig(t)
	c.linked(t, c.user, readOnly())

	require.NoError(t, c.svc.UnlinkChat(t.Context(), "T0ACME", "U0ANA", service.ActorSystem))

	assert.Zero(t, c.rows.SessionCount())
	last := c.events.all()[1]
	assert.Equal(t, service.ActionSlackUnlink, last.Action)
	assert.Equal(t, service.ActorSystem, last.Actor)
	assert.Equal(t, "Ana", last.Target)

	require.NoError(t, c.svc.UnlinkChat(t.Context(), "T0ACME", "U0ANA", service.ActorSystem), "unlinking twice is not an error")
	assert.Len(t, c.events.all(), 2)
}

func TestRevokingTheSlackSessionOnTheAgentsPageUnlinksAndNamesTheSlackUser(t *testing.T) {
	c := newChatRig(t)
	c.linked(t, c.admin, readOnly())
	c.link.User, c.link.UserName, c.link.Email = "U0BOB", "Bob", ""
	c.linked(t, c.user, readOnly())

	views, err := c.svc.AgentSessions(t.Context(), c.admin.Scope)
	require.NoError(t, err)
	require.Len(t, views, 2)
	for _, v := range views {
		assert.Equal(t, "slack", v.ClientKind)
		assert.Equal(t, "Acme Slack", v.ChatWorkspace)
		assert.Contains(t, []string{"Ana", "Bob"}, v.ChatUser)
	}

	var bob service.AgentSessionView
	for _, v := range views {
		if v.ChatUser == "Bob" {
			bob = v
		}
	}
	require.NoError(t, c.svc.RevokeAgentSession(t.Context(), c.admin.Scope, bob.ID))

	_, err = c.svc.AuthenticateChat(t.Context(), "T0ACME", "U0BOB")
	assert.ErrorIs(t, err, service.ErrChatNotLinked)
	last := c.events.all()[len(c.events.all())-1]
	assert.Equal(t, service.ActionSlackUnlink, last.Action)
	assert.Equal(t, "Bob", last.Target)
}

func TestTooManyLinkRequestsFromOneSlackUserAreRefused(t *testing.T) {
	c := newChatRig(t)

	var err error
	for range 6 {
		_, err = c.svc.StartChatLink(t.Context(), c.link)
	}

	assert.ErrorIs(t, err, service.ErrChatLinkRate)
}

func TestCancellingALinkSpendsItAndLandsInTheConsole(t *testing.T) {
	c := newChatRig(t)
	token := c.start(t)

	redirect, err := c.svc.Deny(t.Context(), c.user, token)

	require.NoError(t, err)
	assert.Equal(t, oauthIssuer+"/app/", redirect, "a refusal also lands in the console")
	assert.Zero(t, c.rows.SessionCount())
	_, err = c.svc.Approve(t.Context(), c.user, token, c.consentFor(c.user, readOnly()))
	assert.ErrorIs(t, err, service.ErrAuthorizationGone)
}
