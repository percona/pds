package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/percona/pds/adapter/internal/api"
	"github.com/percona/pds/adapter/internal/auth"
	"github.com/percona/pds/adapter/internal/client/sixta"
	"github.com/percona/pds/adapter/internal/client/sixta/sixtatest"
	"github.com/percona/pds/adapter/internal/config"
	"github.com/percona/pds/adapter/internal/engine"
	"github.com/percona/pds/adapter/internal/features"
	"github.com/percona/pds/adapter/internal/hub"
	"github.com/percona/pds/adapter/internal/log"
	"github.com/percona/pds/adapter/internal/service"
	"github.com/percona/pds/adapter/internal/sixtainputs"
	"github.com/percona/pds/adapter/internal/testutil"
)

const (
	readsTeamA     = uint(1)
	readsTeamB     = uint(2)
	readsOrg       = uint(1)
	readsDatabase  = "spoke-a/pds.orders"
	readsDatabaseP = "/api/databases/spoke-a/pds.orders"
)

type sixtaReadsHTTP struct {
	srv      *api.Server
	fake     *sixtatest.Server
	reads    *testutil.SixtaReadStore
	pipeline *service.SixtaReads
	hubA     *hub.Service
	tokenA   string
	book     *service.MemoryBook
}

// newSixtaReadsHTTP builds a control plane with two Teams of one Organization,
// each with its own hub and its own environment named spoke-a, Sixta enabled for
// the Organization, and the fake Connect behind the pipeline.
func newSixtaReadsHTTP(t *testing.T, flags map[string]bool) *sixtaReadsHTTP {
	t.Helper()

	h := &sixtaReadsHTTP{fake: sixtatest.NewServer(t), book: service.NewMemoryBook(nil)}
	lookup := &memoryTokenTeams{}
	var hubB *hub.Service
	h.hubA, _ = newTeamHub(t)
	hubB, _ = newTeamHub(t)
	var err error
	h.tokenA, err = h.hubA.IssueJoin(t.Context(), "spoke-a")
	require.NoError(t, err)
	lookup.remember(h.tokenA, readsTeamA)
	_, err = hubB.IssueJoin(t.Context(), "spoke-a")
	require.NoError(t, err)
	hubs := map[uint]*hub.Service{readsTeamA: h.hubA, readsTeamB: hubB}

	client, err := sixta.New(sixta.Options{BaseURL: h.fake.URL, PartnerCredential: sixtatest.PartnerCredential})
	require.NoError(t, err)
	h.reads = testutil.NewSixtaReadStore(map[uint]uint{readsTeamA: readsOrg, readsTeamB: readsOrg})
	connection := service.NewSixta(testutil.NewSixtaStore(), client, nil, service.SixtaOptions{
		Partner: true, PurgeReads: h.reads.DeleteOrganization,
	})
	require.NoError(t, connection.Enable(t.Context(), auth.Scope{OrganizationID: readsOrg, OrganizationName: "Acme", UserName: "Ada"}))

	set, err := features.New(flags)
	require.NoError(t, err)
	t.Cleanup(func() { _ = set.Close(context.Background()) })

	activity := service.NewActivity(nil, service.ActivityOptions{})
	activity.UseBook(h.book)
	h.pipeline = service.NewSixtaReads(connection, h.reads, activity, service.SixtaReadsOptions{
		Calls: map[sixtainputs.Read]service.SixtaCalls{
			sixtainputs.ReadHealth: func(in *sixtainputs.Inputs) []sixta.ToolCall {
				return []sixta.ToolCall{{Name: "sixta_health_check", Arguments: map[string]any{"settings": in.Outputs[0].Text}}}
			},
		},
		Enabled: func(ctx context.Context) bool { return set.Enabled(ctx, features.Sixta) },
	})

	databases := service.NewDatabase(engine.NewRegistry(), service.WithHubFor(func(ctx context.Context) (*hub.Service, error) {
		team, ok := auth.TeamFromContext(ctx)
		if !ok || hubs[team] == nil {
			return nil, errors.New("a team is required")
		}

		return hubs[team], nil
	}))
	h.srv = api.NewServer(api.Deps{
		Config: config.Config{
			Addr: ":8080", Env: config.EnvDev, Organization: "*", EverestNamespace: testEverestNamespace,
			HubGitDir: "/tmp/hub-git", HubPublicURL: "https://hub.example",
		},
		Logger: log.New(io.Discard, log.FormatJSON, slog.LevelDebug), Auth: signedIn{}, Databases: databases,
		Activity: activity, TokenTeams: lookup, Features: set, SixtaReads: h.pipeline,
	})

	return h
}

func (h *sixtaReadsHTTP) beat(t *testing.T, beat map[string]any) hub.HeartbeatReply {
	t.Helper()

	beat["environment"], beat["namespace"] = "spoke-a", "pds"
	payload, err := json.Marshal(beat)
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/api/internal/environments/spoke-a/heartbeat", bytes.NewReader(payload))
	req.Header.Set("Authorization", "Bearer "+h.tokenA)
	rec := httptest.NewRecorder()
	h.srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var reply hub.HeartbeatReply
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &reply))

	return reply
}

func ordersBeat() map[string]any {
	return map[string]any{"instances": []map[string]any{{"name": "orders", "namespace": "pds", "engine": "postgresql"}}}
}

// collect queues a health read of orders and answers it the way an agent would.
func (h *sixtaReadsHTTP) collect(t *testing.T) {
	t.Helper()

	queued, err := h.pipeline.QueueCollect(auth.WithTeam(t.Context(), readsTeamA), h.hubA, readsDatabase, sixtainputs.ReadHealth)
	require.NoError(t, err)
	require.True(t, queued)

	var work []hub.Work
	for _, item := range h.beat(t, ordersBeat()).Work {
		if item.Kind == hub.WorkSixtaCollect {
			work = append(work, item)
		}
	}
	require.Len(t, work, 1, "the agent is handed the read on its next beat")

	beat := ordersBeat()
	beat["results"] = []map[string]any{{
		"id": work[0].ID,
		"inputs": map[string]any{
			"engine": "postgresql", "read": "health", "at": time.Now().UTC(),
			"outputs": []map[string]any{{"name": "settings", "status": "ok", "text": "name\tsetting\nfsync\ton\n"}},
		},
	}}
	h.beat(t, beat)
}

func (h *sixtaReadsHTTP) get(team uint, path string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set(testTeamHeader, strconv.Itoa(int(team)))
	rec := httptest.NewRecorder()
	h.srv.ServeHTTP(rec, req)

	return rec
}

func (h *sixtaReadsHTTP) storedFor(team uint) int {
	got, err := h.pipeline.Latest(auth.WithTeam(context.Background(), team), readsDatabase)
	if err != nil {
		return -1
	}

	return len(got.Reads)
}

func TestADatabaseSixtaReadRouteAnswers501WhileThePreviewIsOff(t *testing.T) {
	h := newSixtaReadsHTTP(t, nil)
	h.beat(t, ordersBeat())

	rec := h.get(readsTeamA, readsDatabaseP+"/sixta")

	assert.Equal(t, http.StatusNotImplemented, rec.Code)
	assert.Equal(t, "The Sixta surface is turned off.", decodeBody(t, rec)["message"])
}

func TestADatabaseWithNoSixtaReadsHasNoFindings(t *testing.T) {
	h := newSixtaReadsHTTP(t, sixtaOn)
	h.beat(t, ordersBeat())

	rec := h.get(readsTeamA, readsDatabaseP+"/sixta")

	require.Equal(t, http.StatusOK, rec.Code)
	assert.JSONEq(t, `{"findings":[],"reads":[]}`, rec.Body.String())
}

func TestAFinishedCollectionBecomesTheDatabasesStoredReadAndItsRoute(t *testing.T) {
	h := newSixtaReadsHTTP(t, sixtaOn)
	h.beat(t, ordersBeat())

	h.collect(t)

	require.Eventually(t, func() bool { return h.storedFor(readsTeamA) == 1 }, 5*time.Second, 10*time.Millisecond)
	calls := h.fake.Calls()
	require.Len(t, calls, 1)
	assert.Equal(t, "sixta_health_check", calls[0].Tool)
	assert.Equal(t, "name\tsetting\nfsync\ton\n", calls[0].Arguments["settings"])
	assert.Equal(t, readsDatabase, calls[0].Meta["database"])

	rec := h.get(readsTeamA, readsDatabaseP+"/sixta")
	require.Equal(t, http.StatusOK, rec.Code)
	body := decodeBody(t, rec)
	findings := body["findings"].([]any)
	require.Len(t, findings, 2)
	first := findings[0].(map[string]any)
	assert.Equal(t, "shared_buffers_low", first["id"])
	assert.Equal(t, "health", first["kind"])
	assert.Equal(t, "warning", first["severity"])
	assert.Equal(t, "Raise shared_buffers to about a quarter of the memory.", first["recommendation"])
	assert.NotEmpty(t, first["firstSeen"])
	assert.NotEmpty(t, first["readAt"])
	reads := body["reads"].([]any)
	require.Len(t, reads, 1)
	read := reads[0].(map[string]any)
	assert.Equal(t, "Two things stand out on this PostgreSQL database.", read["report"])
	assert.Equal(t, true, read["synthesis"])
	assert.EqualValues(t, 2, read["findingCount"])

	history := h.get(readsTeamA, readsDatabaseP+"/history")
	require.Equal(t, http.StatusOK, history.Code)
	assert.Contains(t, history.Body.String(), "Sixta: health check, 2 findings (warning)")
}

func TestAnotherTeamsDatabaseOfTheSameIdIsNotFoundAndReadsNothing(t *testing.T) {
	h := newSixtaReadsHTTP(t, sixtaOn)
	h.beat(t, ordersBeat())
	h.collect(t)
	require.Eventually(t, func() bool { return h.storedFor(readsTeamA) == 1 }, 5*time.Second, 10*time.Millisecond)

	rec := h.get(readsTeamB, readsDatabaseP+"/sixta")

	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.NotContains(t, rec.Body.String(), "shared_buffers")
	assert.Zero(t, h.storedFor(readsTeamB))
}

func TestACollectionTheHubNeverAskedForIsNotStored(t *testing.T) {
	h := newSixtaReadsHTTP(t, sixtaOn)
	beat := ordersBeat()
	beat["results"] = []map[string]any{{
		"id":     "wrk_forged",
		"inputs": map[string]any{"engine": "postgresql", "read": "health", "outputs": []map[string]any{}},
	}}

	h.beat(t, beat)

	time.Sleep(50 * time.Millisecond)
	assert.Empty(t, h.fake.Calls())
	assert.Zero(t, h.reads.Count())
}

func TestADatabaseThatLeavesTheEnvironmentTakesItsReadsWithIt(t *testing.T) {
	h := newSixtaReadsHTTP(t, sixtaOn)
	h.beat(t, ordersBeat())
	h.collect(t)
	require.Eventually(t, func() bool { return h.storedFor(readsTeamA) == 1 }, 5*time.Second, 10*time.Millisecond)

	omitted := map[string]any{"omitInstances": true}
	h.beat(t, omitted)
	assert.Equal(t, 1, h.storedFor(readsTeamA), "a beat that could not list databases says nothing about them")

	h.beat(t, map[string]any{"instances": []map[string]any{}})

	assert.Zero(t, h.storedFor(readsTeamA))
}
