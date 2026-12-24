package api_test

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/percona/pds/adapter/internal/api"
	"github.com/percona/pds/adapter/internal/auth"
	"github.com/percona/pds/adapter/internal/client/sixta"
	"github.com/percona/pds/adapter/internal/client/sixta/sixtatest"
	"github.com/percona/pds/adapter/internal/features"
	"github.com/percona/pds/adapter/internal/log"
	"github.com/percona/pds/adapter/internal/service"
	"github.com/percona/pds/adapter/internal/testutil"
)

type sixtaHTTP struct {
	srv    *api.Server
	fake   *sixtatest.Server
	rows   *testutil.SixtaStore
	events *recordedEvents
	logs   *bytes.Buffer
}

// newSixtaHTTP builds the router with the Sixta service on an in-memory store
// and the fake Connect. partner false is a self-hosted control plane.
func newSixtaHTTP(t *testing.T, flags map[string]bool, partner bool) *sixtaHTTP {
	t.Helper()

	h := &sixtaHTTP{fake: sixtatest.NewServer(t), rows: testutil.NewSixtaStore(), events: &recordedEvents{}, logs: &bytes.Buffer{}}
	options := sixta.Options{BaseURL: h.fake.URL}
	if partner {
		options.PartnerCredential = sixtatest.PartnerCredential
	}
	client, err := sixta.New(options)
	require.NoError(t, err)

	set, err := features.New(flags)
	require.NoError(t, err)
	t.Cleanup(func() { _ = set.Close(context.Background()) })

	h.srv = api.NewServer(api.Deps{
		Config: testConfig(), Logger: log.New(h.logs, log.FormatJSON, slog.LevelDebug), Auth: signedIn{},
		Connections: service.NewConnections(&memStore{}, service.ConnectionsOptions{}),
		Sixta:       service.NewSixta(h.rows, client, h.events, service.SixtaOptions{Partner: partner}),
		Features:    set,
	})

	return h
}

func (h *sixtaHTTP) as(t *testing.T, role, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()

	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, target, reader)
	req.Header.Set(testRoleHeader, role)
	rec := httptest.NewRecorder()
	h.srv.ServeHTTP(rec, req)

	return rec
}

func (h *sixtaHTTP) admin(t *testing.T, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()

	return h.as(t, auth.RoleAdmin, method, target, body)
}

var sixtaOn = map[string]bool{features.Sixta: true}

// sixtaWrites is every route that changes the connection.
var sixtaWrites = []struct{ method, target, body string }{
	{http.MethodPost, "/api/connections/sixta/enable", ""},
	{http.MethodPost, "/api/connections/sixta/pause", ""},
	{http.MethodPost, "/api/connections/sixta/resume", ""},
	{http.MethodPost, "/api/connections/sixta/disable", ""},
	{http.MethodPut, "/api/connections/sixta/token", `{"token":"pasted-token-9"}`},
	{http.MethodDelete, "/api/connections/sixta", ""},
}

func TestSixtaIsOffByDefaultAndEveryRouteAnswers501(t *testing.T) {
	h := newSixtaHTTP(t, nil, true)

	for _, route := range sixtaWrites {
		rec := h.admin(t, route.method, route.target, route.body)

		assert.Equal(t, http.StatusNotImplemented, rec.Code, route.method+" "+route.target)
		assert.Equal(t, "The Sixta surface is turned off.", decodeBody(t, rec)["message"])
	}
	assert.Empty(t, h.fake.PartnerRequests(), "a turned off surface calls nobody")

	connections := decodeBody(t, h.admin(t, http.MethodGet, "/api/connections", ""))
	assert.NotContains(t, connections, "sixta")
}

func TestSixtaFlagIsPublishedOffUntilItIsTurnedOn(t *testing.T) {
	off := decodeBody(t, newSixtaHTTP(t, nil, true).admin(t, http.MethodGet, "/api/features", ""))
	on := decodeBody(t, newSixtaHTTP(t, sixtaOn, true).admin(t, http.MethodGet, "/api/features", ""))

	assert.Equal(t, false, off["flags"].(map[string]any)[features.Sixta])
	assert.Equal(t, true, on["flags"].(map[string]any)[features.Sixta])
}

func TestSixtaWritesAreForAnAdminOnly(t *testing.T) {
	h := newSixtaHTTP(t, sixtaOn, true)

	for _, route := range sixtaWrites {
		rec := h.as(t, auth.RoleUser, route.method, route.target, route.body)

		assert.Equal(t, http.StatusForbidden, rec.Code, route.method+" "+route.target)
		assert.Equal(t, api.CodeForbidden, decodeBody(t, rec)["code"])
	}
	assert.Empty(t, h.fake.PartnerRequests())
	assert.Empty(t, h.events.all())
}

func TestSixtaAnyMemberReadsTheStateButNotTheToken(t *testing.T) {
	h := newSixtaHTTP(t, sixtaOn, true)
	require.Equal(t, http.StatusOK, h.admin(t, http.MethodPost, "/api/connections/sixta/enable", "").Code)
	token, err := h.rows.Token(t.Context(), 1)
	require.NoError(t, err)

	rec := h.as(t, auth.RoleUser, http.MethodGet, "/api/connections", "")

	require.Equal(t, http.StatusOK, rec.Code)
	sixtaState := decodeBody(t, rec)["sixta"].(map[string]any)
	assert.Equal(t, "enabled", sixtaState["state"])
	assert.Equal(t, "partner", sixtaState["mode"])
	assert.NotContains(t, rec.Body.String(), token)
}

func TestSixtaNotConnectedStateOnTheConnectionsPage(t *testing.T) {
	h := newSixtaHTTP(t, sixtaOn, true)

	got := decodeBody(t, h.admin(t, http.MethodGet, "/api/connections", ""))

	assert.Equal(t, map[string]any{"mode": "partner", "state": "not_connected"}, got["sixta"])
	assert.Contains(t, got, "servicenow", "the other connections are still reported")
}

func TestSixtaEnablePauseResumeAndDisableAnswerTheNewState(t *testing.T) {
	h := newSixtaHTTP(t, sixtaOn, true)

	for _, step := range []struct{ action, state string }{
		{"enable", "enabled"}, {"pause", "paused"}, {"resume", "enabled"}, {"disable", "disabled"},
	} {
		rec := h.admin(t, http.MethodPost, "/api/connections/sixta/"+step.action, "")

		require.Equal(t, http.StatusOK, rec.Code, step.action+": "+rec.Body.String())
		assert.Equal(t, step.state, decodeBody(t, rec)["state"], step.action)
	}

	var actions []string
	for _, event := range h.events.all() {
		actions = append(actions, event.Action)
	}
	assert.Equal(t, []string{
		service.ActionSixtaEnable, service.ActionSixtaPause, service.ActionSixtaResume, service.ActionSixtaDisable,
	}, actions)
}

func TestSixtaEnableAnswersTheStatusWithoutTheToken(t *testing.T) {
	h := newSixtaHTTP(t, sixtaOn, true)

	rec := h.admin(t, http.MethodPost, "/api/connections/sixta/enable", "")

	require.Equal(t, http.StatusOK, rec.Code)
	body := decodeBody(t, rec)
	assert.Equal(t, "enabled", body["state"])
	assert.Equal(t, "partner", body["source"])
	assert.Equal(t, "partner", body["mode"])
	assert.NotEmpty(t, body["enabledAt"])
	assert.NotContains(t, rec.Body.String(), "fake-org-token")
	assert.NotContains(t, rec.Body.String(), "token")
	assert.NotContains(t, h.logs.String(), "fake-org-token")
}

func TestSixtaTwiceEnabledIsAConflict(t *testing.T) {
	h := newSixtaHTTP(t, sixtaOn, true)
	require.Equal(t, http.StatusOK, h.admin(t, http.MethodPost, "/api/connections/sixta/enable", "").Code)

	rec := h.admin(t, http.MethodPost, "/api/connections/sixta/enable", "")

	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Equal(t, "Sixta is already enabled for this organization.", decodeBody(t, rec)["message"])
}

func TestSixtaChangesFromTheWrongStateAreAConflict(t *testing.T) {
	h := newSixtaHTTP(t, sixtaOn, true)

	notConnected := h.admin(t, http.MethodPost, "/api/connections/sixta/pause", "")
	assert.Equal(t, http.StatusConflict, notConnected.Code)
	assert.Equal(t, "Sixta is not connected for this organization.", decodeBody(t, notConnected)["message"])

	require.Equal(t, http.StatusOK, h.admin(t, http.MethodPost, "/api/connections/sixta/enable", "").Code)
	wrongState := h.admin(t, http.MethodPost, "/api/connections/sixta/resume", "")
	assert.Equal(t, http.StatusConflict, wrongState.Code)
	assert.Equal(t, "Sixta is not in a state where that is possible. Refresh and try again.", decodeBody(t, wrongState)["message"])
}

func TestSixtaDownIsADownstreamFailureThatKeepsTheCause(t *testing.T) {
	h := newSixtaHTTP(t, sixtaOn, true)
	h.fake.FailPartner(http.StatusServiceUnavailable, "down")

	rec := h.admin(t, http.MethodPost, "/api/connections/sixta/enable", "")

	assert.Equal(t, http.StatusBadGateway, rec.Code)
	assert.Equal(t, "Sixta could not be reached. Try again in a moment.", decodeBody(t, rec)["message"])
	assert.NotContains(t, rec.Body.String(), "down", "what Sixta said stays in the log")
}

func TestSixtaRefusingThePartnerCredentialIsADownstreamFailure(t *testing.T) {
	h := newSixtaHTTP(t, sixtaOn, true)
	h.fake.FailPartner(http.StatusForbidden, "partner credential refused")

	rec := h.admin(t, http.MethodPost, "/api/connections/sixta/enable", "")

	assert.Equal(t, http.StatusBadGateway, rec.Code)
	assert.Equal(t, "Sixta did not accept that. Try again later, or contact Percona support.", decodeBody(t, rec)["message"])
}

func TestSixtaSelfHostedPastesAndDisconnects(t *testing.T) {
	h := newSixtaHTTP(t, sixtaOn, false)

	state := decodeBody(t, h.admin(t, http.MethodGet, "/api/connections", ""))["sixta"].(map[string]any)
	assert.Equal(t, map[string]any{"mode": "paste", "state": "not_connected"}, state)

	pasted := h.admin(t, http.MethodPut, "/api/connections/sixta/token", `{"token":"  pasted-token-9  "}`)
	require.Equal(t, http.StatusOK, pasted.Code, pasted.Body.String())
	body := decodeBody(t, pasted)
	assert.Equal(t, "enabled", body["state"])
	assert.Equal(t, "pasted", body["source"])
	assert.Equal(t, "paste", body["mode"])
	assert.NotContains(t, pasted.Body.String(), "pasted-token-9")

	disconnected := h.admin(t, http.MethodDelete, "/api/connections/sixta", "")
	require.Equal(t, http.StatusOK, disconnected.Code, disconnected.Body.String())
	assert.Equal(t, "not_connected", decodeBody(t, disconnected)["state"])
	assert.Empty(t, h.fake.PartnerRequests(), "a self-hosted control plane never calls the partner API")
}

func TestSixtaSelfHostedOffersNoEnablePauseResumeOrDisable(t *testing.T) {
	h := newSixtaHTTP(t, sixtaOn, false)

	enable := h.admin(t, http.MethodPost, "/api/connections/sixta/enable", "")
	assert.Equal(t, http.StatusConflict, enable.Code)
	assert.Equal(t, "That is not available for this connection. Paste a token from Sixta, or disconnect it.", decodeBody(t, enable)["message"])

	require.Equal(t, http.StatusOK, h.admin(t, http.MethodPut, "/api/connections/sixta/token", `{"token":"pasted-token-9"}`).Code)
	for _, action := range []string{"pause", "resume", "disable"} {
		rec := h.admin(t, http.MethodPost, "/api/connections/sixta/"+action, "")

		assert.Equal(t, http.StatusConflict, rec.Code, action)
	}
}

func TestSixtaHostedControlPlaneTakesNoPasteAndNoDisconnect(t *testing.T) {
	h := newSixtaHTTP(t, sixtaOn, true)

	paste := h.admin(t, http.MethodPut, "/api/connections/sixta/token", `{"token":"pasted-token-9"}`)
	assert.Equal(t, http.StatusConflict, paste.Code)
	assert.Equal(t, "This control plane connects Sixta for you. Use Enable, Pause or Disable instead.", decodeBody(t, paste)["message"])

	require.Equal(t, http.StatusOK, h.admin(t, http.MethodPost, "/api/connections/sixta/enable", "").Code)
	assert.Equal(t, http.StatusConflict, h.admin(t, http.MethodDelete, "/api/connections/sixta", "").Code)
}

func TestSixtaPasteRefusesABadTokenBody(t *testing.T) {
	h := newSixtaHTTP(t, sixtaOn, false)

	for name, body := range map[string]string{
		"missing":    `{}`,
		"empty":      `{"token":""}`,
		"two words":  `{"token":"two words"}`,
		"not json":   `nope`,
		"wrong type": `{"token":3}`,
	} {
		rec := h.admin(t, http.MethodPut, "/api/connections/sixta/token", body)

		assert.Equal(t, http.StatusBadRequest, rec.Code, name)
	}
}

func TestSixtaPastedTokenNeverReachesAnEventOrALog(t *testing.T) {
	h := newSixtaHTTP(t, sixtaOn, false)

	require.Equal(t, http.StatusOK, h.admin(t, http.MethodPut, "/api/connections/sixta/token", `{"token":"pasted-token-9"}`).Code)
	h.admin(t, http.MethodPut, "/api/connections/sixta/token", `{"token":"two pasted-token-9"}`)

	assert.NotContains(t, h.logs.String(), "pasted-token-9")
	for _, event := range h.events.all() {
		assert.NotContains(t, event.Detail+event.Error+event.Target, "pasted-token-9")
	}
	assert.Len(t, h.events.all(), 2)
}

func TestSixtaWithoutTheServiceAnswers501(t *testing.T) {
	set, err := features.New(sixtaOn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = set.Close(context.Background()) })
	srv := api.NewServer(api.Deps{
		Config: testConfig(), Logger: log.New(io.Discard, log.FormatJSON, slog.LevelDebug), Auth: signedIn{}, Features: set,
	})
	req := httptest.NewRequest(http.MethodPost, "/api/connections/sixta/enable", nil)
	req.Header.Set(testRoleHeader, auth.RoleAdmin)
	rec := httptest.NewRecorder()

	srv.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusNotImplemented, rec.Code)
	assert.Equal(t, "Sixta is not available on this control plane.", decodeBody(t, rec)["message"])
}
