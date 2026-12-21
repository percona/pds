package api_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/percona/pds/adapter/internal/service"
	"github.com/percona/pds/adapter/internal/store"
)

// chatWorkspaces connects the Slack workspace T0ACME to acme and T0GLOBEX to globex.
type chatWorkspaces struct{}

func (chatWorkspaces) WorkspaceOrganization(_ context.Context, id string) (uint, error) {
	switch id {
	case "T0ACME":
		return 1, nil
	case "T0GLOBEX":
		return 2, nil
	}

	return 0, store.ErrSlackWorkspaceUnknown
}

type noNotice struct{}

func (noNotice) Linked(context.Context, store.ChatLink, service.ChatLinkSummary) {}

func newChatWorld(t *testing.T, flags map[string]bool) *consentWorld {
	t.Helper()

	if flags == nil {
		flags = map[string]bool{"slack": true}
	}

	return newConsentWorld(t, flags, service.WithOAuthChat(chatWorkspaces{}, noNotice{}))
}

func slackLink(workspace, email string) store.ChatLink {
	return store.ChatLink{
		Workspace: workspace, WorkspaceName: "Acme Slack", User: "U0ANA", UserName: "Ana", Email: email,
		Channel: "D0ANA", Thread: "1.1",
	}
}

func (w *consentWorld) chatLink(t *testing.T, link store.ChatLink) string {
	t.Helper()

	token, err := w.svc.StartChatLink(t.Context(), link)
	require.NoError(t, err)

	return token
}

func (w *consentWorld) open(t *testing.T, target string, cookie *http.Cookie) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequest(http.MethodGet, target, nil)
	if cookie != nil {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	w.srv.ServeHTTP(rec, req)

	return rec
}

func TestOpeningALinkSignedOutSendsThePersonToSignInAndBack(t *testing.T) {
	w := newChatWorld(t, nil)
	token := w.chatLink(t, slackLink("T0ACME", ""))

	rec := w.open(t, "/oauth/chat-link?request="+url.QueryEscape(token), nil)

	require.Equal(t, http.StatusFound, rec.Code)
	assert.Equal(t, "/app/login?next="+url.QueryEscape("/oauth/chat-link?request="+token), rec.Header().Get("Location"))
}

func TestOpeningALinkSignedInShowsTheConsentPage(t *testing.T) {
	w := newChatWorld(t, nil)
	token := w.chatLink(t, slackLink("T0ACME", ""))

	rec := w.open(t, "/oauth/chat-link?request="+url.QueryEscape(token), w.as(t, "ann"))

	require.Equal(t, http.StatusFound, rec.Code)
	assert.Equal(t, "/app/authorize-agent?request="+url.QueryEscape(token), rec.Header().Get("Location"))
}

func TestALinkWorksWithSlackOnAndAgentsOff(t *testing.T) {
	w := newChatWorld(t, map[string]bool{"slack": true, "mcp": false})
	token := w.chatLink(t, slackLink("T0ACME", ""))

	rec := w.open(t, "/oauth/chat-link?request="+url.QueryEscape(token), w.as(t, "ann"))
	assert.Equal(t, http.StatusFound, rec.Code)

	rec = w.consent(t, "lookup", w.as(t, "ann"), decision{"request": token})
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

func TestALinkIsNotFoundWhileSlackAndAgentsAreOff(t *testing.T) {
	w := newChatWorld(t, map[string]bool{"slack": false, "mcp": false})

	rec := w.open(t, "/oauth/chat-link?request=x", w.as(t, "ann"))

	assert.Equal(t, http.StatusNotFound, rec.Code)
}

func TestTheConsentPageDescribesTheSlackAccountToLink(t *testing.T) {
	w := newChatWorld(t, nil)
	token := w.chatLink(t, slackLink("T0ACME", ""))

	rec := w.consent(t, "lookup", w.as(t, "ann"), decision{"request": token})

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	body := jsonBody(t, rec)
	client := body["client"].(map[string]any)
	assert.Equal(t, "Slack", client["name"])
	assert.Equal(t, "slack", client["kind"])
	assert.Equal(t, map[string]any{"workspace": "Acme Slack", "user": "Ana"}, client["chat"])
	organizations := body["organizations"].([]any)
	require.Len(t, organizations, 1, "ann also belongs to globex, which is not this workspace's Organization")
	first := organizations[0].(map[string]any)
	assert.Equal(t, "acme", first["name"])
	assert.Equal(t, "change", first["access"], "delete is never offered")
	assert.Equal(t, false, first["passwords"])
	assert.Equal(t, false, first["sqlWrites"])
}

func TestApprovingALinkMakesTheSessionAndLandsInTheConsole(t *testing.T) {
	w := newChatWorld(t, nil)
	token := w.chatLink(t, slackLink("T0ACME", ""))

	rec := w.consent(t, "approve", w.as(t, "ann"), approval(token, 1, 1, "read"))

	assert.Equal(t, oauthTestIssuer+"/app/", w.redirectOf(t, rec).String())
	assert.Equal(t, "slack", w.mem.OnlySession().ClientKind)
}

func TestALinkRefusedForAnotherOrganizationSaysSo(t *testing.T) {
	w := newChatWorld(t, nil)
	token := w.chatLink(t, slackLink("T0GLOBEX", ""))

	rec := w.consent(t, "lookup", w.as(t, "bob"), decision{"request": token})

	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "This Slack workspace is connected to a different organization.")
	assert.Zero(t, w.mem.SessionCount())

	rec = w.consent(t, "approve", w.as(t, "bob"), approval(w.chatLink(t, slackLink("T0GLOBEX", "")), 1, 2, "read"))
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "This Slack workspace is connected to a different organization.")
}

func TestALinkRefusedForDifferingEmailsSaysSo(t *testing.T) {
	w := newChatWorld(t, nil)
	cookie := w.as(t, "ann")
	token := w.chatLink(t, slackLink("T0ACME", "someone.else@example.com"))

	rec := w.consent(t, "approve", cookie, approval(token, 1, 1, "read"))

	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "The email on your Slack account is not the email on your PDS account.")
	assert.Zero(t, w.mem.SessionCount())
}

func TestASlackSessionIsListedWithItsWorkspaceAndSlackUserAndRevokingUnlinks(t *testing.T) {
	w := newChatWorld(t, nil)
	token := w.chatLink(t, slackLink("T0ACME", ""))
	ann := w.as(t, "ann")
	require.Equal(t, http.StatusOK, w.consent(t, "approve", ann, approval(token, 1, 1, "read")).Code)

	rec := w.open(t, "/api/agent-sessions/", ann)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	sessions := jsonBody(t, rec)["sessions"].([]any)
	require.Len(t, sessions, 1)
	session := sessions[0].(map[string]any)
	assert.Equal(t, "slack", session["kind"])
	assert.Equal(t, "Acme Slack", session["chatWorkspace"])
	assert.Equal(t, "Ana", session["chatUser"])

	req := httptest.NewRequest(http.MethodDelete, "/api/agent-sessions/"+session["id"].(string), nil)
	req.AddCookie(ann)
	del := httptest.NewRecorder()
	w.srv.ServeHTTP(del, req)
	assert.Equal(t, http.StatusNoContent, del.Code)

	_, err := w.svc.AuthenticateChat(t.Context(), "T0ACME", "U0ANA")
	assert.ErrorIs(t, err, service.ErrChatNotLinked)
}
