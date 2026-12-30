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

type sixtaAlertsHTTP struct {
	srv      *api.Server
	fake     *sixtatest.Server
	pipeline *service.SixtaReads
	token    string
}

// newSixtaAlertsHTTP is a control plane with one Team, Sixta enabled for its
// Organization, and the alert plan behind the pipeline.
func newSixtaAlertsHTTP(t *testing.T) *sixtaAlertsHTTP {
	t.Helper()

	h := &sixtaAlertsHTTP{fake: sixtatest.NewServer(t)}
	lookup := &memoryTokenTeams{}
	hubA, _ := newTeamHub(t)
	var err error
	h.token, err = hubA.IssueJoin(t.Context(), "spoke-a")
	require.NoError(t, err)
	lookup.remember(h.token, readsTeamA)

	client, err := sixta.New(sixta.Options{BaseURL: h.fake.URL, PartnerCredential: sixtatest.PartnerCredential})
	require.NoError(t, err)
	reads := testutil.NewSixtaReadStore(map[uint]uint{readsTeamA: readsOrg})
	connection := service.NewSixta(testutil.NewSixtaStore(), client, nil, service.SixtaOptions{Partner: true, PurgeReads: reads.DeleteOrganization})
	require.NoError(t, connection.Enable(t.Context(), auth.Scope{OrganizationID: readsOrg, OrganizationName: "Acme", UserName: "Ada"}))

	set, err := features.New(sixtaOn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = set.Close(context.Background()) })

	activity := service.NewActivity(nil, service.ActivityOptions{})
	activity.UseBook(service.NewMemoryBook(nil))
	h.pipeline = service.NewSixtaReads(connection, reads, activity, service.SixtaReadsOptions{
		Calls:   map[sixtainputs.Read]service.SixtaCalls{sixtainputs.ReadDiagnose: service.SixtaDiagnoseCalls},
		Enabled: func(ctx context.Context) bool { return set.Enabled(ctx, features.Sixta) },
	})

	databases := service.NewDatabase(engine.NewRegistry(), service.WithHubFor(func(ctx context.Context) (*hub.Service, error) {
		if team, ok := auth.TeamFromContext(ctx); !ok || team != readsTeamA {
			return nil, errors.New("a team is required")
		}

		return hubA, nil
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

func (h *sixtaAlertsHTTP) beat(t *testing.T, alerts []map[string]any, results ...map[string]any) hub.HeartbeatReply {
	t.Helper()

	beat := ordersBeat()
	beat["environment"], beat["namespace"] = "spoke-a", "pds"
	beat["alerts"] = map[string]any{"at": time.Now().UTC(), "total": len(alerts), "items": alerts}
	if len(results) > 0 {
		beat["results"] = results
	}
	payload, err := json.Marshal(beat)
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/api/internal/environments/spoke-a/heartbeat", bytes.NewReader(payload))
	req.Header.Set("Authorization", "Bearer "+h.token)
	rec := httptest.NewRecorder()
	h.srv.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var reply hub.HeartbeatReply
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &reply))

	return reply
}

func firingDisk(startsAt time.Time) map[string]any {
	return map[string]any{
		"fingerprint": "fp-disk", "rule": "disk_used", "severity": "warning", "startsAt": startsAt.UTC(),
		"summary": "The data volume on orders-pg-db-0 is over 85% full.",
		"labels":  map[string]string{"cluster": "orders", "namespace": "pds", "node_name": "orders-pg-db-0"},
	}
}

func sixtaWork(reply hub.HeartbeatReply) []hub.Work {
	var out []hub.Work
	for _, item := range reply.Work {
		if item.Kind == hub.WorkSixtaCollect {
			out = append(out, item)
		}
	}

	return out
}

func TestAFiringAlertOnABeatBecomesOneAlertReadThatSixtaAnswers(t *testing.T) {
	h := newSixtaAlertsHTTP(t)
	h.fake.OnTool("sixta_diagnose", func(sixtatest.Call) sixtatest.Reply {
		result := sixtatest.HealthCheck()

		return sixtatest.Reply{Result: &result}
	})
	alert := firingDisk(time.Now().Add(-time.Minute))

	// The first beat tells the control plane the alert is firing; the next one
	// brings the read to the agent; the agent answers on the one after.
	h.beat(t, []map[string]any{alert})
	work := sixtaWork(h.beat(t, []map[string]any{alert}))
	require.Len(t, work, 1, "one read, however many beats carry the same alert")
	assert.Equal(t, sixtainputs.ReadDiagnose, work[0].Read)
	assert.Equal(t, "pds.orders", work[0].Database)
	assert.Empty(t, sixtaWork(h.beat(t, []map[string]any{alert})), "the repeat notification queues nothing more")

	h.beat(t, []map[string]any{alert}, map[string]any{
		"id": work[0].ID,
		"inputs": map[string]any{
			"engine": "postgresql", "read": "diagnose", "at": time.Now().UTC(),
			"outputs": []map[string]any{{"name": "metric_series", "status": "ok", "text": "time\tcpu_percent\n"}},
		},
	})

	require.Eventually(t, func() bool { return len(h.fake.Calls()) == 1 }, 5*time.Second, 10*time.Millisecond)
	call := h.fake.Calls()[0]
	assert.Equal(t, "sixta_diagnose", call.Tool)
	assert.Contains(t, call.Arguments["symptom"], "Alert disk_used (warning) on orders-pg-db-0")
	assert.Equal(t, "time\tcpu_percent\n", call.Arguments["diagnostics"])
	assert.Equal(t, "alert", call.Meta["event"])
	assert.Equal(t, readsDatabase, call.Meta["database"])
}

func TestABeatWithNoAlertsQueuesNoAlertRead(t *testing.T) {
	h := newSixtaAlertsHTTP(t)

	h.beat(t, nil)
	reply := h.beat(t, nil)

	assert.Empty(t, sixtaWork(reply))
	assert.Empty(t, h.fake.Calls())
}
