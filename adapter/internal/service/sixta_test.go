package service_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/percona/pds/adapter/internal/auth"
	"github.com/percona/pds/adapter/internal/client/sixta"
	"github.com/percona/pds/adapter/internal/client/sixta/sixtatest"
	"github.com/percona/pds/adapter/internal/log"
	"github.com/percona/pds/adapter/internal/service"
	"github.com/percona/pds/adapter/internal/store"
	"github.com/percona/pds/adapter/internal/testutil"
)

const sixtaOrganization = uint(7)

var sixtaAdmin = auth.Scope{
	UserID: 3, UserName: "Ada", OrganizationID: sixtaOrganization, OrganizationName: "Acme", Role: auth.RoleAdmin,
	Team: auth.Team{ID: 11, Name: "default"},
}

var sixtaNow = time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)

type sixtaWorld struct {
	fake   *sixtatest.Server
	rows   *testutil.SixtaStore
	svc    *service.Sixta
	events *recordingSpy
	purged []uint
	logs   *bytes.Buffer
	ctx    context.Context
}

// newSixtaWorld builds the service against the fake Connect. partner false is a
// self-hosted control plane: no partner credential, so a token is pasted.
func newSixtaWorld(t *testing.T, partner bool) *sixtaWorld {
	t.Helper()

	w := &sixtaWorld{fake: sixtatest.NewServer(t), rows: testutil.NewSixtaStore(), events: &recordingSpy{}, logs: &bytes.Buffer{}}
	options := sixta.Options{BaseURL: w.fake.URL}
	if partner {
		options.PartnerCredential = sixtatest.PartnerCredential
	}
	client, err := sixta.New(options)
	require.NoError(t, err)

	w.svc = service.NewSixta(w.rows, client, w.events, service.SixtaOptions{
		Partner: partner,
		Now:     func() time.Time { return sixtaNow },
		PurgeReads: func(_ context.Context, organization uint) error {
			w.purged = append(w.purged, organization)

			return nil
		},
	})
	w.ctx = log.NewContext(t.Context(), log.New(w.logs, log.FormatJSON, slog.LevelDebug))

	return w
}

func (w *sixtaWorld) enable(t *testing.T) {
	t.Helper()

	require.NoError(t, w.svc.Enable(w.ctx, sixtaAdmin))
}

func (w *sixtaWorld) token(t *testing.T) string {
	t.Helper()

	token, err := w.rows.Token(w.ctx, sixtaOrganization)
	require.NoError(t, err)

	return token
}

func (w *sixtaWorld) state(t *testing.T) string {
	t.Helper()

	status, err := w.svc.Status(w.ctx, sixtaOrganization)
	require.NoError(t, err)

	return status.State
}

// assertNoToken fails when the token shows up anywhere a person or a log could
// read it: the status, the activity, the log lines, or an error.
func (w *sixtaWorld) assertNoToken(t *testing.T, token string, errs ...error) {
	t.Helper()

	status, err := w.svc.Status(w.ctx, sixtaOrganization)
	require.NoError(t, err)
	body, err := json.Marshal(status)
	require.NoError(t, err)
	assert.NotContains(t, string(body), token)

	events, err := json.Marshal(w.events.all())
	require.NoError(t, err)
	assert.NotContains(t, string(events), token)
	assert.NotContains(t, w.logs.String(), token)
	for _, err := range errs {
		if err != nil {
			assert.NotContains(t, err.Error(), token)
		}
	}
}

func TestSixtaIsNotConnectedUntilAnAdminEnablesIt(t *testing.T) {
	w := newSixtaWorld(t, true)

	status, err := w.svc.Status(w.ctx, sixtaOrganization)

	require.NoError(t, err)
	assert.Equal(t, service.SixtaNotConnected, status.State)
	assert.Equal(t, service.SixtaModePartner, status.Mode)
	assert.Nil(t, status.Allowance)
	assert.Empty(t, w.fake.PartnerRequests(), "nothing is provisioned by default")
}

func TestSixtaStatusNamesPasteModeWithoutAPartnerCredential(t *testing.T) {
	w := newSixtaWorld(t, false)

	status, err := w.svc.Status(w.ctx, sixtaOrganization)

	require.NoError(t, err)
	assert.Equal(t, service.SixtaModePaste, status.Mode)
	assert.Equal(t, service.SixtaNotConnected, status.State)
}

func TestSixtaEnableCreatesASixtaOrganizationAndStoresItsToken(t *testing.T) {
	w := newSixtaWorld(t, true)

	require.NoError(t, w.svc.Enable(w.ctx, sixtaAdmin))

	requests := w.fake.PartnerRequests()
	require.Len(t, requests, 1)
	assert.Equal(t, "POST /partner/v1/organizations", requests[0].Route)
	assert.Contains(t, requests[0].Body, `"name":"Acme"`)
	assert.Contains(t, requests[0].Body, `"external_id":"7"`)

	row, err := w.rows.Get(w.ctx, sixtaOrganization)
	require.NoError(t, err)
	assert.Equal(t, store.SixtaEnabled, row.State)
	assert.Equal(t, store.SixtaSourcePartner, row.Source)
	assert.Equal(t, "Ada", row.EnabledBy)
	assert.True(t, sixtaNow.Equal(row.EnabledAt))
	assert.Equal(t, "org_1", row.SixtaOrganizationID)
	assert.Equal(t, sixtatest.StatusActive, w.fake.OrganizationStatus("org_1"))

	status, err := w.svc.Status(w.ctx, sixtaOrganization)
	require.NoError(t, err)
	assert.Equal(t, service.SixtaModePartner, status.Mode)
	assert.Equal(t, store.SixtaEnabled, status.State)
	assert.Equal(t, store.SixtaSourcePartner, status.Source)
	assert.Equal(t, "Ada", status.EnabledBy)
	require.NotNil(t, status.EnabledAt)
	assert.True(t, sixtaNow.Equal(*status.EnabledAt))

	event := w.events.only(t)
	assert.Equal(t, service.ActionSixtaEnable, event.Action)
	assert.Equal(t, service.OutcomeSucceeded, event.Outcome)
	w.assertNoToken(t, w.token(t))
}

func TestSixtaEnableTwiceCreatesNoSecondSixtaOrganization(t *testing.T) {
	w := newSixtaWorld(t, true)
	w.enable(t)

	err := w.svc.Enable(w.ctx, sixtaAdmin)

	require.ErrorIs(t, err, store.ErrSixtaConnected)
	assert.Len(t, w.fake.PartnerRequests(), 1)
	assert.Equal(t, sixtatest.StatusActive, w.fake.OrganizationStatus("org_1"))
}

// racingSixtaStore reads no connection and then finds one when it writes, as a
// second click that landed between the two would.
type racingSixtaStore struct {
	*testutil.SixtaStore
}

func (racingSixtaStore) Get(context.Context, uint) (store.SixtaConnection, error) {
	return store.SixtaConnection{}, store.ErrSixtaNotConnected
}

func (racingSixtaStore) Connect(context.Context, store.SixtaConnect) error {
	return store.ErrSixtaConnected
}

func TestSixtaEnableRevokesTheSurplusOrganizationWhenAnotherClickWonTheRace(t *testing.T) {
	w := newSixtaWorld(t, true)
	client, err := sixta.New(sixta.Options{BaseURL: w.fake.URL, PartnerCredential: sixtatest.PartnerCredential})
	require.NoError(t, err)
	svc := service.NewSixta(racingSixtaStore{w.rows}, client, w.events, service.SixtaOptions{Partner: true})

	err = svc.Enable(w.ctx, sixtaAdmin)

	require.ErrorIs(t, err, store.ErrSixtaConnected)
	assert.Equal(t, sixtatest.StatusRevoked, w.fake.OrganizationStatus("org_1"), "the organization that lost is not left running")
}

func TestSixtaEnableNamesTheInstallInTheExternalID(t *testing.T) {
	w := newSixtaWorld(t, true)
	client, err := sixta.New(sixta.Options{BaseURL: w.fake.URL, PartnerCredential: sixtatest.PartnerCredential})
	require.NoError(t, err)
	svc := service.NewSixta(w.rows, client, w.events, service.SixtaOptions{Partner: true, Install: "pds.example.com"})

	require.NoError(t, svc.Enable(w.ctx, sixtaAdmin))

	requests := w.fake.PartnerRequests()
	require.Len(t, requests, 1)
	assert.Contains(t, requests[0].Body, `"external_id":"pds.example.com/7"`)
}

func TestSixtaEnableNeedsAPartnerCredential(t *testing.T) {
	w := newSixtaWorld(t, false)

	err := w.svc.Enable(w.ctx, sixtaAdmin)

	require.ErrorIs(t, err, service.ErrSixtaPartnerRequired)
	assert.Empty(t, w.fake.PartnerRequests())
	assert.Equal(t, service.SixtaNotConnected, w.state(t))
}

func TestSixtaEnableWhenSixtaRefusesStoresNothingAndRecordsTheFailure(t *testing.T) {
	w := newSixtaWorld(t, true)
	w.fake.FailPartner(http.StatusForbidden, "partner credential refused")

	err := w.svc.Enable(w.ctx, sixtaAdmin)

	require.ErrorIs(t, err, service.ErrSixtaRefused)
	assert.Equal(t, service.SixtaNotConnected, w.state(t))
	event := w.events.only(t)
	assert.Equal(t, service.ActionSixtaEnable, event.Action)
	assert.Equal(t, service.OutcomeFailed, event.Outcome)
}

func TestSixtaEnableWhenSixtaIsDownIsUnreachable(t *testing.T) {
	w := newSixtaWorld(t, true)
	w.fake.Close()

	err := w.svc.Enable(w.ctx, sixtaAdmin)

	require.ErrorIs(t, err, service.ErrSixtaUnreachable)
	assert.Equal(t, service.SixtaNotConnected, w.state(t))
}

// failingSixtaStore cannot write the connection.
type failingSixtaStore struct {
	*testutil.SixtaStore
}

func (failingSixtaStore) Connect(context.Context, store.SixtaConnect) error {
	return errors.New("the database is read only")
}

func TestSixtaEnableRevokesTheOrganizationItCouldNotKeepTheTokenOf(t *testing.T) {
	w := newSixtaWorld(t, true)
	client, err := sixta.New(sixta.Options{BaseURL: w.fake.URL, PartnerCredential: sixtatest.PartnerCredential})
	require.NoError(t, err)
	svc := service.NewSixta(failingSixtaStore{w.rows}, client, w.events, service.SixtaOptions{Partner: true})

	err = svc.Enable(w.ctx, sixtaAdmin)

	require.Error(t, err)
	assert.Equal(t, sixtatest.StatusRevoked, w.fake.OrganizationStatus("org_1"), "a token nobody holds is not left working")
	assert.NotContains(t, err.Error(), "fake-org-token")
}

func TestSixtaPauseAndResumeFollowSixtasState(t *testing.T) {
	w := newSixtaWorld(t, true)
	w.enable(t)

	require.NoError(t, w.svc.Pause(w.ctx, sixtaOrganization))
	assert.Equal(t, store.SixtaPaused, w.state(t))
	assert.Equal(t, sixtatest.StatusPaused, w.fake.OrganizationStatus("org_1"))

	require.NoError(t, w.svc.Resume(w.ctx, sixtaOrganization))
	assert.Equal(t, store.SixtaEnabled, w.state(t))
	assert.Equal(t, sixtatest.StatusActive, w.fake.OrganizationStatus("org_1"))

	var actions []string
	for _, event := range w.events.all() {
		actions = append(actions, event.Action)
	}
	assert.Equal(t, []string{service.ActionSixtaEnable, service.ActionSixtaPause, service.ActionSixtaResume}, actions)
}

func TestSixtaPauseKeepsTheStoredReads(t *testing.T) {
	w := newSixtaWorld(t, true)
	w.enable(t)

	require.NoError(t, w.svc.Pause(w.ctx, sixtaOrganization))

	assert.Empty(t, w.purged, "Pause stops events and keeps findings")
}

func TestSixtaPauseIsRefusedFromTheWrongState(t *testing.T) {
	w := newSixtaWorld(t, true)
	w.enable(t)
	require.NoError(t, w.svc.Pause(w.ctx, sixtaOrganization))
	before := len(w.fake.PartnerRequests())

	require.ErrorIs(t, w.svc.Pause(w.ctx, sixtaOrganization), store.ErrSixtaState)

	assert.Len(t, w.fake.PartnerRequests(), before, "a refused change makes no call to Sixta")
}

func TestSixtaResumeIsRefusedWhenNotPaused(t *testing.T) {
	w := newSixtaWorld(t, true)
	w.enable(t)

	require.ErrorIs(t, w.svc.Resume(w.ctx, sixtaOrganization), store.ErrSixtaState)
}

func TestSixtaChangesNeedAConnection(t *testing.T) {
	w := newSixtaWorld(t, true)

	for name, change := range map[string]func(context.Context, uint) error{
		"pause": w.svc.Pause, "resume": w.svc.Resume, "disable": w.svc.Disable, "disconnect": w.svc.Disconnect,
	} {
		t.Run(name, func(t *testing.T) {
			require.ErrorIs(t, change(w.ctx, sixtaOrganization), store.ErrSixtaNotConnected)
		})
	}
	assert.Empty(t, w.fake.PartnerRequests())
}

func TestSixtaPauseWhenSixtaIsDownLeavesTheStateAlone(t *testing.T) {
	w := newSixtaWorld(t, true)
	w.enable(t)
	w.fake.FailPartner(http.StatusServiceUnavailable, "down")

	err := w.svc.Pause(w.ctx, sixtaOrganization)

	require.ErrorIs(t, err, service.ErrSixtaUnreachable)
	assert.Equal(t, store.SixtaEnabled, w.state(t))
	last := w.events.all()[len(w.events.all())-1]
	assert.Equal(t, service.ActionSixtaPause, last.Action)
	assert.Equal(t, service.OutcomeFailed, last.Outcome)
}

func TestSixtaDisableRevokesAtSixtaDeletesTheReadsAndDropsTheToken(t *testing.T) {
	w := newSixtaWorld(t, true)
	w.enable(t)
	token := w.token(t)

	require.NoError(t, w.svc.Disable(w.ctx, sixtaOrganization))

	assert.Equal(t, sixtatest.StatusRevoked, w.fake.OrganizationStatus("org_1"))
	assert.Equal(t, []uint{sixtaOrganization}, w.purged)
	assert.Equal(t, store.SixtaDisabled, w.state(t))
	_, err := w.rows.Token(w.ctx, sixtaOrganization)
	require.ErrorIs(t, err, store.ErrSixtaNotConnected)
	last := w.events.all()[len(w.events.all())-1]
	assert.Equal(t, service.ActionSixtaDisable, last.Action)
	w.assertNoToken(t, token)
}

func TestSixtaDisableWorksFromPaused(t *testing.T) {
	w := newSixtaWorld(t, true)
	w.enable(t)
	require.NoError(t, w.svc.Pause(w.ctx, sixtaOrganization))

	require.NoError(t, w.svc.Disable(w.ctx, sixtaOrganization))

	assert.Equal(t, store.SixtaDisabled, w.state(t))
}

func TestSixtaDisableTwiceIsRefused(t *testing.T) {
	w := newSixtaWorld(t, true)
	w.enable(t)
	require.NoError(t, w.svc.Disable(w.ctx, sixtaOrganization))

	require.ErrorIs(t, w.svc.Disable(w.ctx, sixtaOrganization), store.ErrSixtaState)
}

func TestSixtaDisableKeepsTheConnectionWhenSixtaCannotRevoke(t *testing.T) {
	w := newSixtaWorld(t, true)
	w.enable(t)
	w.fake.FailPartner(http.StatusServiceUnavailable, "down")

	err := w.svc.Disable(w.ctx, sixtaOrganization)

	require.ErrorIs(t, err, service.ErrSixtaUnreachable)
	assert.Equal(t, store.SixtaEnabled, w.state(t))
	assert.Empty(t, w.purged, "nothing is deleted while the token still works")
}

func TestSixtaDisableToleratesAnOrganizationSixtaNoLongerKnows(t *testing.T) {
	w := newSixtaWorld(t, true)
	w.rows.Seed(store.SixtaConnection{
		OrganizationID: sixtaOrganization, State: store.SixtaEnabled, Source: store.SixtaSourcePartner,
		SixtaOrganizationID: "org_gone", Sealed: "sealed",
	}, "token")

	require.NoError(t, w.svc.Disable(w.ctx, sixtaOrganization))

	assert.Equal(t, store.SixtaDisabled, w.state(t))
}

func TestSixtaEnableAgainAfterDisableMakesANewSixtaOrganization(t *testing.T) {
	w := newSixtaWorld(t, true)
	w.enable(t)
	require.NoError(t, w.svc.Disable(w.ctx, sixtaOrganization))

	require.NoError(t, w.svc.Enable(w.ctx, sixtaAdmin))

	assert.Equal(t, store.SixtaEnabled, w.state(t))
	assert.Equal(t, sixtatest.StatusActive, w.fake.OrganizationStatus("org_2"))
}

func TestSixtaPasteStoresAPastedTokenWithoutCallingSixta(t *testing.T) {
	w := newSixtaWorld(t, false)

	require.NoError(t, w.svc.Paste(w.ctx, sixtaAdmin, "  pasted-token-9  "))

	row, err := w.rows.Get(w.ctx, sixtaOrganization)
	require.NoError(t, err)
	assert.Equal(t, store.SixtaEnabled, row.State)
	assert.Equal(t, store.SixtaSourcePasted, row.Source)
	assert.Equal(t, "Ada", row.EnabledBy)
	assert.Equal(t, "pasted-token-9", w.token(t))
	assert.Empty(t, w.fake.PartnerRequests())
	assert.Empty(t, w.fake.Calls())

	event := w.events.only(t)
	assert.Equal(t, service.ActionSixtaPaste, event.Action)
	w.assertNoToken(t, "pasted-token-9")
}

func TestSixtaPasteReplacesAnEarlierPaste(t *testing.T) {
	w := newSixtaWorld(t, false)
	require.NoError(t, w.svc.Paste(w.ctx, sixtaAdmin, "first-token"))

	require.NoError(t, w.svc.Paste(w.ctx, sixtaAdmin, "second-token"))

	assert.Equal(t, "second-token", w.token(t))
}

func TestSixtaPasteNeedsAToken(t *testing.T) {
	w := newSixtaWorld(t, false)

	require.ErrorIs(t, w.svc.Paste(w.ctx, sixtaAdmin, "   "), service.ErrSixtaToken)
	require.ErrorIs(t, w.svc.Paste(w.ctx, sixtaAdmin, "two words"), service.ErrSixtaToken)
	assert.Equal(t, service.SixtaNotConnected, w.state(t))
}

func TestSixtaPasteIsOnlyForAControlPlaneWithoutAPartnerCredential(t *testing.T) {
	w := newSixtaWorld(t, true)

	require.ErrorIs(t, w.svc.Paste(w.ctx, sixtaAdmin, "a-token"), service.ErrSixtaNotPasted)
	assert.Equal(t, service.SixtaNotConnected, w.state(t))
}

func TestSixtaDisconnectRemovesAPastedTokenAndDeletesTheReads(t *testing.T) {
	w := newSixtaWorld(t, false)
	require.NoError(t, w.svc.Paste(w.ctx, sixtaAdmin, "pasted-token-9"))

	require.NoError(t, w.svc.Disconnect(w.ctx, sixtaOrganization))

	assert.Equal(t, service.SixtaNotConnected, w.state(t))
	assert.Equal(t, []uint{sixtaOrganization}, w.purged)
	assert.Empty(t, w.fake.PartnerRequests(), "a pasted token has no partner organization to revoke")
	last := w.events.all()[len(w.events.all())-1]
	assert.Equal(t, service.ActionSixtaDisconnect, last.Action)
}

func TestSixtaDisconnectIsNotForAPartnerConnection(t *testing.T) {
	w := newSixtaWorld(t, true)
	w.enable(t)

	require.ErrorIs(t, w.svc.Disconnect(w.ctx, sixtaOrganization), service.ErrSixtaNotPasted)
	assert.Equal(t, store.SixtaEnabled, w.state(t))
}

func TestSixtaPauseResumeAndDisableNeedAPartnerCredential(t *testing.T) {
	w := newSixtaWorld(t, false)
	require.NoError(t, w.svc.Paste(w.ctx, sixtaAdmin, "pasted-token-9"))

	for name, change := range map[string]func(context.Context, uint) error{
		"pause": w.svc.Pause, "resume": w.svc.Resume, "disable": w.svc.Disable,
	} {
		t.Run(name, func(t *testing.T) {
			require.ErrorIs(t, change(w.ctx, sixtaOrganization), service.ErrSixtaPartnerRequired)
		})
	}
	assert.Equal(t, store.SixtaEnabled, w.state(t))
}

func TestSixtaRemoveOrganizationRevokesItsSixtaOrganization(t *testing.T) {
	for name, prepare := range map[string]func(*sixtaWorld, *testing.T){
		"enabled": func(w *sixtaWorld, t *testing.T) { w.enable(t) },
		"paused": func(w *sixtaWorld, t *testing.T) {
			w.enable(t)
			require.NoError(t, w.svc.Pause(w.ctx, sixtaOrganization))
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newSixtaWorld(t, true)
			prepare(w, t)

			require.NoError(t, w.svc.RemoveOrganization(w.ctx, sixtaOrganization))

			assert.Equal(t, sixtatest.StatusRevoked, w.fake.OrganizationStatus("org_1"))
			assert.Equal(t, []uint{sixtaOrganization}, w.purged)
			assert.Equal(t, service.SixtaNotConnected, w.state(t))
		})
	}
}

func TestSixtaRemoveOrganizationKeepsTheRowWhenSixtaCannotRevoke(t *testing.T) {
	w := newSixtaWorld(t, true)
	w.enable(t)
	w.fake.FailPartner(http.StatusServiceUnavailable, "down")

	err := w.svc.RemoveOrganization(w.ctx, sixtaOrganization)

	require.ErrorIs(t, err, service.ErrSixtaUnreachable)
	assert.Equal(t, store.SixtaEnabled, w.state(t), "the token is not forgotten while it still works")
}

func TestSixtaRemoveOrganizationNeedsNothingWhenNothingWasConnected(t *testing.T) {
	w := newSixtaWorld(t, true)

	require.NoError(t, w.svc.RemoveOrganization(w.ctx, sixtaOrganization))

	assert.Empty(t, w.fake.PartnerRequests())
}

func TestSixtaRemoveOrganizationDoesNotRevokeADisabledOrPastedConnection(t *testing.T) {
	w := newSixtaWorld(t, true)
	w.enable(t)
	require.NoError(t, w.svc.Disable(w.ctx, sixtaOrganization))
	before := len(w.fake.PartnerRequests())

	require.NoError(t, w.svc.RemoveOrganization(w.ctx, sixtaOrganization))

	assert.Len(t, w.fake.PartnerRequests(), before)
	assert.Equal(t, service.SixtaNotConnected, w.state(t))

	pasted := newSixtaWorld(t, false)
	require.NoError(t, pasted.svc.Paste(pasted.ctx, sixtaAdmin, "pasted-token-9"))
	require.NoError(t, pasted.svc.RemoveOrganization(pasted.ctx, sixtaOrganization))
	assert.Equal(t, []uint{sixtaOrganization}, pasted.purged)
	assert.Empty(t, pasted.fake.PartnerRequests())
}

func TestSixtaCallToolSendsTheOrganizationTokenAndKeepsTheAllowance(t *testing.T) {
	w := newSixtaWorld(t, true)
	w.enable(t)
	token := w.token(t)

	result, err := w.svc.CallTool(w.ctx, sixtaOrganization, sixta.ToolCall{Name: "sixta_health_check"})

	require.NoError(t, err)
	require.NotNil(t, result)
	calls := w.fake.Calls()
	require.Len(t, calls, 1)
	assert.Equal(t, token, calls[0].Token)

	status, err := w.svc.Status(w.ctx, sixtaOrganization)
	require.NoError(t, err)
	require.NotNil(t, status.Allowance)
	assert.Equal(t, 12, status.Allowance.Used)
	assert.Equal(t, 30, status.Allowance.Limit)
	assert.True(t, status.Allowance.Synthesis, "full reads remain while the allowance is not spent")
	assert.Equal(t, "https://sixta.example/talk-to-sixta", status.Allowance.TalkToSixtaURL)
	require.NotNil(t, status.Allowance.ResetsAt)
	assert.True(t, time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC).Equal(*status.Allowance.ResetsAt))
	w.assertNoToken(t, token)
}

func TestSixtaAllowanceReportsSynthesisOffOnceTheAllowanceIsSpent(t *testing.T) {
	w := newSixtaWorld(t, true)
	w.enable(t)
	w.fake.OnTool("sixta_health_check", func(sixtatest.Call) sixtatest.Reply {
		result := sixtatest.HealthCheck()
		result.Allowance = &sixta.Allowance{Used: 30, Limit: 30, ResetsAt: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)}

		return sixtatest.Reply{Result: &result}
	})

	_, err := w.svc.CallTool(w.ctx, sixtaOrganization, sixta.ToolCall{Name: "sixta_health_check"})
	require.NoError(t, err)

	status, err := w.svc.Status(w.ctx, sixtaOrganization)
	require.NoError(t, err)
	require.NotNil(t, status.Allowance)
	assert.False(t, status.Allowance.Synthesis)
}

func TestSixtaCallToolRefusesWhatIsNotEnabledWithoutCallingSixta(t *testing.T) {
	w := newSixtaWorld(t, true)

	_, err := w.svc.CallTool(w.ctx, sixtaOrganization, sixta.ToolCall{Name: "sixta_health_check"})
	require.ErrorIs(t, err, service.ErrSixtaNotEnabled)

	w.enable(t)
	require.NoError(t, w.svc.Pause(w.ctx, sixtaOrganization))
	_, err = w.svc.CallTool(w.ctx, sixtaOrganization, sixta.ToolCall{Name: "sixta_health_check"})
	require.ErrorIs(t, err, service.ErrSixtaNotEnabled)

	assert.Empty(t, w.fake.Calls())
}

func TestSixtaTokenRefusedMovesTheConnectionToDisabled(t *testing.T) {
	w := newSixtaWorld(t, true)
	w.enable(t)
	token := w.token(t)
	client := w.fake.Client(t)
	require.NoError(t, client.RevokeOrganization(w.ctx, "org_1"), "Sixta revoked it behind our back")

	_, err := w.svc.CallTool(w.ctx, sixtaOrganization, sixta.ToolCall{Name: "sixta_health_check"})

	require.ErrorIs(t, err, sixta.ErrInvalidToken)
	assert.Equal(t, store.SixtaDisabled, w.state(t))
	assert.Equal(t, []uint{sixtaOrganization}, w.purged)
	_, tokenErr := w.rows.Token(w.ctx, sixtaOrganization)
	require.ErrorIs(t, tokenErr, store.ErrSixtaNotConnected)

	events := w.events.all()
	event := events[len(events)-1]
	assert.Equal(t, service.ActionSixtaDisable, event.Action)
	assert.Equal(t, service.ActorSystem, event.Actor)
	w.assertNoToken(t, token, err)
}

func TestSixtaOtherFailuresLeaveTheConnectionAlone(t *testing.T) {
	for name, tc := range map[string]struct {
		reply sixtatest.Reply
		want  error
	}{
		"rate limited": {sixtatest.Reply{Status: http.StatusTooManyRequests, RetryAfter: "30"}, sixta.ErrRateLimited},
		"unavailable":  {sixtatest.Reply{Status: http.StatusServiceUnavailable}, sixta.ErrUnavailable},
	} {
		t.Run(name, func(t *testing.T) {
			w := newSixtaWorld(t, true)
			w.enable(t)
			w.fake.OnTool("sixta_health_check", func(sixtatest.Call) sixtatest.Reply { return tc.reply })

			_, err := w.svc.CallTool(w.ctx, sixtaOrganization, sixta.ToolCall{Name: "sixta_health_check"})

			require.ErrorIs(t, err, tc.want)
			assert.Equal(t, store.SixtaEnabled, w.state(t))
			assert.Empty(t, w.purged)
		})
	}
}

func TestSixtaPausedAtSixtaIsReportedAndLeavesTheConnectionAlone(t *testing.T) {
	w := newSixtaWorld(t, true)
	w.enable(t)
	require.NoError(t, w.fake.Client(t).PauseOrganization(w.ctx, "org_1"))

	_, err := w.svc.CallTool(w.ctx, sixtaOrganization, sixta.ToolCall{Name: "sixta_health_check"})

	require.ErrorIs(t, err, sixta.ErrPaused)
	assert.Equal(t, store.SixtaEnabled, w.state(t))
}

func TestSixtaEnabledReportsWhetherReadsMayRun(t *testing.T) {
	w := newSixtaWorld(t, true)

	enabled, err := w.svc.Enabled(w.ctx, sixtaOrganization)
	require.NoError(t, err)
	assert.False(t, enabled)

	w.enable(t)
	enabled, err = w.svc.Enabled(w.ctx, sixtaOrganization)
	require.NoError(t, err)
	assert.True(t, enabled)

	require.NoError(t, w.svc.Pause(w.ctx, sixtaOrganization))
	enabled, err = w.svc.Enabled(w.ctx, sixtaOrganization)
	require.NoError(t, err)
	assert.False(t, enabled)
}

func TestSixtaNilServiceIsNotAvailable(t *testing.T) {
	var svc *service.Sixta

	_, err := svc.Status(t.Context(), 1)
	require.ErrorIs(t, err, service.ErrSixtaUnavailable)
	require.ErrorIs(t, svc.Enable(t.Context(), sixtaAdmin), service.ErrSixtaUnavailable)
	require.NoError(t, svc.RemoveOrganization(t.Context(), 1), "an Organization with no Sixta service has nothing to revoke")
}
