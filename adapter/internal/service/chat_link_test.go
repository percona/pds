package service_test

import (
	"log/slog"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/percona/pds/adapter/internal/auth"
	"github.com/percona/pds/adapter/internal/client/clientmeta"
	"github.com/percona/pds/adapter/internal/oauth"
	"github.com/percona/pds/adapter/internal/service"
	"github.com/percona/pds/adapter/internal/store"
	"github.com/percona/pds/adapter/internal/testutil"
)

type linkWorld struct {
	*inboundWorld
	rows   *testutil.MemoryOAuthStore
	people *fakeOAuthPeople
	oauth  *service.OAuth
	limits *fakeOAuthLimits
	ada    auth.Identity
	events *recordingSpy
	sent   int
}

func newLinkWorld(t *testing.T) *linkWorld {
	t.Helper()

	w := &linkWorld{
		inboundWorld: newInboundWorld(t),
		rows:         testutil.NewMemoryOAuthStore(),
		events:       &recordingSpy{},
	}
	placement := store.Placement{
		UserID: 7, Username: "Ada", Email: "ada@example.com", OrganizationID: 1, OrganizationName: "Acme",
		Role: auth.RoleUser, TeamID: 5, TeamName: "payments",
	}
	w.people = &fakeOAuthPeople{
		placements: map[uint]store.Placement{7: placement},
		teams:      map[uint][]auth.Team{1: {{ID: 5, Name: "payments"}}},
	}
	w.ada = auth.Identity{Subject: "user:7", Method: store.SignInOIDC, Scope: auth.Scope{
		UserID: 7, UserName: "Ada", OrganizationID: 1, Role: auth.RoleUser, Team: auth.Team{ID: 5, Name: "payments"},
	}}

	clock := func() time.Time { return w.now }
	logger := slog.New(slog.NewJSONHandler(w.logs, nil))
	out := service.NewChatOutbound(w.platform, "https://pds.example")
	w.limits = &fakeOAuthLimits{settings: store.AISettings{Access: "change_delete", SlackConversations: store.SlackChange}}
	w.oauth = service.NewOAuth(w.rows, w.people, w.limits,
		&fakeClientDocs{docs: map[string]clientmeta.Document{}}, "https://pds.example",
		service.WithOAuthClock(clock), service.WithOAuthRecorder(w.events),
		service.WithOAuthChat(w.workspaces, service.NewChatLinkNotice(out, logger)))
	w.inbound = service.NewChatInbound(w.platform, w.svc,
		service.WithInboundClock(func() time.Time { return w.clock }), service.WithInboundLogger(logger),
		service.WithInboundLinking(service.NewChatLinking(w.platform, out, w.oauth, w.svc, logger)))

	return w
}

// deliver sends one event of the given kind from the Slack user, and waits for
// what it started.
func (w *linkWorld) deliver(kind service.ChatEventKind) {
	w.sent++
	w.platform.delivery = service.ChatDelivery{
		WorkspaceID: "T0ACME", AppID: "A0APP", EventID: "Ev" + string(rune('A'+w.sent)), Event: kind,
		UserID: "U0ANA", Channel: "D0ANA", Thread: "1700000000.000100",
	}
	_, _ = w.receive(`{}`)
	w.inbound.Wait()
}

// linkToken is the request token in the link the last offer carried.
func (w *linkWorld) linkToken(t *testing.T) string {
	t.Helper()

	offers, _, _ := w.platform.sent()
	require.NotEmpty(t, offers)
	parsed, err := url.Parse(offers[len(offers)-1].link)
	require.NoError(t, err)

	return parsed.Query().Get("request")
}

func (w *linkWorld) link(t *testing.T) {
	t.Helper()

	w.deliver(service.ChatEventMessage)
	_, err := w.oauth.Approve(t.Context(), w.ada, w.linkToken(t), service.Consent{
		OrganizationID: 1, TeamID: 5, Grants: oauth.Grants{Access: auth.AccessChange},
	})
	require.NoError(t, err)
}

var askedIn = service.ChatTarget{WorkspaceID: "T0ACME", UserID: "U0ANA", Channel: "D0ANA", Thread: "1700000000.000100"}

func TestAnUnlinkedMemberIsOfferedAConnectLinkInTheirThread(t *testing.T) {
	w := newLinkWorld(t)

	w.deliver(service.ChatEventMessage)

	offers, says, _ := w.platform.sent()
	require.Len(t, offers, 1)
	assert.Empty(t, says)
	assert.Equal(t, askedIn, offers[0].to)
	assert.Equal(t, "Connect your PDS account to use PDS here.", offers[0].text)
	assert.True(t, strings.HasPrefix(offers[0].link, "https://pds.example/oauth/chat-link?request="))

	screen, err := w.oauth.ConsentScreen(t.Context(), w.ada, w.linkToken(t))
	require.NoError(t, err)
	assert.Equal(t, "Ana", screen.Chat.UserName)
	assert.Equal(t, "Acme", screen.Chat.WorkspaceName, "the workspace is named as Slack named it")
}

func TestAGuestOrExternalUserIsToldOnlyMembersMayUsePDS(t *testing.T) {
	w := newLinkWorld(t)
	w.platform.people = map[string]service.ChatPerson{"T0ACME/U0ANA": {DisplayName: "Gus", Member: false}}

	w.deliver(service.ChatEventMessage)

	offers, says, _ := w.platform.sent()
	assert.Empty(t, offers, "no link is made for a guest")
	require.Len(t, says, 1)
	assert.Equal(t, "Only members of this workspace can use PDS here.", says[0].text)
	assert.Equal(t, askedIn, says[0].to)
}

func TestLinkingIsConfirmedOnceInTheThreadWhereThePersonAsked(t *testing.T) {
	w := newLinkWorld(t)

	w.link(t)

	_, says, _ := w.platform.sent()
	require.Len(t, says, 1)
	assert.Equal(t, "Connected as Ada, team payments. Ask again.", says[0].text)
	assert.Equal(t, askedIn, says[0].to)
}

func TestALinkedMembersMessageIsNotOfferedAnotherLink(t *testing.T) {
	w := newLinkWorld(t)
	w.link(t)

	w.deliver(service.ChatEventMessage)

	offers, says, _ := w.platform.sent()
	assert.Len(t, offers, 1, "only the first message was offered a link")
	assert.Len(t, says, 1, "and nothing else was said")
}

func TestAnExpiredLinkIsEndedAndTheMemberIsOfferedToConnectAgain(t *testing.T) {
	w := newLinkWorld(t)
	w.link(t)
	w.now = w.now.Add(31 * 24 * time.Hour)

	w.deliver(service.ChatEventMessage)

	offers, _, _ := w.platform.sent()
	require.Len(t, offers, 2)
	assert.Equal(t, "Your PDS connection expired. Connect again.", offers[1].text)
	assert.Equal(t, askedIn, offers[1].to)
	assert.Zero(t, w.rows.SessionCount())
}

func TestAppHomeShowsWhoThePersonIsConnectedAs(t *testing.T) {
	w := newLinkWorld(t)
	w.link(t)

	w.deliver(service.ChatEventHomeOpened)

	_, _, homes := w.platform.sent()
	require.Len(t, homes, 1)
	assert.Equal(t, "U0ANA", homes[0].user)
	assert.Equal(t, service.ChatHome{Linked: true, Username: "Ada", Team: "payments"}, homes[0].home)
}

func TestAppHomeOffersConnectToSomeoneNotLinked(t *testing.T) {
	w := newLinkWorld(t)

	w.deliver(service.ChatEventHomeOpened)

	_, _, homes := w.platform.sent()
	require.Len(t, homes, 1)
	assert.False(t, homes[0].home.Linked)
	assert.True(t, strings.HasPrefix(homes[0].home.ConnectURL, "https://pds.example/oauth/chat-link?request="))
}

func TestDisconnectingInAppHomeUnlinksAndShowsConnectAgain(t *testing.T) {
	w := newLinkWorld(t)
	w.link(t)

	w.deliver(service.ChatEventDisconnect)

	assert.Zero(t, w.rows.SessionCount())
	_, _, homes := w.platform.sent()
	require.Len(t, homes, 1)
	assert.False(t, homes[0].home.Linked)
	last := w.events.all()[len(w.events.all())-1]
	assert.Equal(t, service.ActionSlackUnlink, last.Action)
	assert.Equal(t, "Ana", last.Target)
	assert.Empty(t, last.Actor, "named for the person, not the system")
}

func TestADeactivatedSlackUserIsUnlinkedBySystemAndNamed(t *testing.T) {
	w := newLinkWorld(t)
	w.link(t)

	w.deliver(service.ChatEventUserLeft)

	assert.Zero(t, w.rows.SessionCount())
	last := w.events.all()[len(w.events.all())-1]
	assert.Equal(t, service.ActionSlackUnlink, last.Action)
	assert.Equal(t, service.ActorSystem, last.Actor)
	assert.Equal(t, "Ana", last.Target)
}
