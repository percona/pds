package agent_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/percona/pds/adapter/internal/agent"
	"github.com/percona/pds/adapter/internal/engine"
	"github.com/percona/pds/adapter/internal/hub"
	"github.com/percona/pds/adapter/internal/sixtainputs"
)

const sixtaPassword = "s3cr3t-admin-password"

// fakeCollector records what it was asked and answers with what a test set.
type fakeCollector struct {
	mu         sync.Mutex
	connection []string
	reads      []sixtainputs.Read
	inputs     func(read sixtainputs.Read) *sixtainputs.Inputs
	err        error
}

func (f *fakeCollector) Collect(_ context.Context, connection string, read sixtainputs.Read) (*sixtainputs.Inputs, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.connection = append(f.connection, connection)
	f.reads = append(f.reads, read)
	if f.err != nil {
		return nil, f.err
	}
	if f.inputs != nil {
		return f.inputs(read), nil
	}

	return &sixtainputs.Inputs{
		Engine: "postgresql", Read: read,
		Outputs: []sixtainputs.Output{{Name: sixtainputs.OutputSettings, Status: sixtainputs.StatusOK, Text: "name\tsetting\nfsync\ton\n"}},
	}, nil
}

func postgresInstance(uri string) engine.Instance {
	instance := engine.Instance{
		ID: "pds.orders", Name: "orders", Namespace: "pds", Engine: "postgresql",
		Status: engine.Status{Phase: engine.PhaseReady},
	}
	if uri != "" {
		instance.Connection = &engine.Connection{Host: "orders-primary", Port: 5432, Username: "postgres", URI: uri}
	}

	return instance
}

// sixtaHub plays the control plane: it hands out the work on the first beat and
// keeps every body it is posted.
type sixtaHub struct {
	mu     sync.Mutex
	work   []hub.Work
	bodies [][]byte
	served bool
	got    chan struct{}
}

func (h *sixtaHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	h.mu.Lock()
	h.bodies = append(h.bodies, raw)
	reply := hub.HeartbeatReply{}
	if !h.served {
		reply.Work = h.work
		h.served = true
	}
	n := len(h.bodies)
	h.mu.Unlock()
	if n >= 2 {
		select {
		case h.got <- struct{}{}:
		default:
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(reply)
}

func (h *sixtaHub) beats(t *testing.T) []hub.Heartbeat {
	t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]hub.Heartbeat, 0, len(h.bodies))
	for _, raw := range h.bodies {
		var beat hub.Heartbeat
		require.NoError(t, json.Unmarshal(raw, &beat))
		out = append(out, beat)
	}

	return out
}

// runSixta runs an agent against a control plane that hands out work, until
// the beats it sends satisfy done, and returns them.
func runSixta(t *testing.T, work []hub.Work, instances []engine.Instance, collectors map[string]sixtainputs.Collector, logger *slog.Logger, done func([]hub.Heartbeat) bool) (*sixtaHub, []hub.Heartbeat) {
	t.Helper()

	control := &sixtaHub{work: work, got: make(chan struct{}, 1)}
	srv := httptest.NewServer(control)
	t.Cleanup(srv.Close)

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		assert.NoError(t, agent.Run(ctx, agent.Options{
			HubURL: srv.URL, Environment: "spoke-a", Namespace: "pds", Interval: 20 * time.Millisecond,
			Databases: &listStub{instances: instances}, Sixta: collectors, Logger: logger,
		}))
	}()

	deadline := time.After(10 * time.Second)
	for {
		select {
		case <-deadline:
			cancel()
			<-finished
			t.Fatal("the agent never posted the beats the test waited for")
		case <-time.After(10 * time.Millisecond):
			if beats := control.beats(t); done(beats) {
				cancel()
				<-finished

				return control, control.beats(t)
			}
		}
	}
}

func silentLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func resultFor(beats []hub.Heartbeat, id string) (hub.WorkResult, int) {
	for i, beat := range beats {
		for _, result := range beat.Results {
			if result.ID == id {
				return result, i
			}
		}
	}

	return hub.WorkResult{}, -1
}

func hasResult(id string) func([]hub.Heartbeat) bool {
	return func(beats []hub.Heartbeat) bool {
		_, at := resultFor(beats, id)

		return at >= 0
	}
}

func TestACollectionRunsAgainstTheDatabaseAndItsInputsRideTheNextBeat(t *testing.T) {
	uri := "postgres://postgres:" + sixtaPassword + "@orders-primary:5432/postgres"
	collector := &fakeCollector{}
	work := []hub.Work{{ID: "wrk_1", Kind: hub.WorkSixtaCollect, Database: "pds.orders", Read: sixtainputs.ReadHealth}}

	_, beats := runSixta(t, work, []engine.Instance{postgresInstance(uri)},
		map[string]sixtainputs.Collector{"postgresql": collector}, silentLogger(), hasResult("wrk_1"))

	assert.Equal(t, []string{uri}, collector.connection, "the database's own admin credential is used, read in the environment")
	assert.Equal(t, []sixtainputs.Read{sixtainputs.ReadHealth}, collector.reads)
	result, at := resultFor(beats, "wrk_1")
	require.Positive(t, at, "the result rides a later beat than the one that brought the work")
	assert.Empty(t, result.Error)
	require.NotNil(t, result.Inputs)
	assert.Equal(t, sixtainputs.ReadHealth, result.Inputs.Read)
	assert.Equal(t, "name\tsetting\nfsync\ton\n", result.Inputs.Outputs[0].Text)
}

func TestTheBeatCarriesNoCredentialWhenItCarriesInputs(t *testing.T) {
	uri := "postgres://postgres:" + sixtaPassword + "@orders-primary:5432/postgres"
	work := []hub.Work{{ID: "wrk_1", Kind: hub.WorkSixtaCollect, Database: "pds.orders", Read: sixtainputs.ReadDigest}}

	control, _ := runSixta(t, work, []engine.Instance{postgresInstance(uri)},
		map[string]sixtainputs.Collector{"postgresql": &fakeCollector{}}, silentLogger(), hasResult("wrk_1"))

	control.mu.Lock()
	defer control.mu.Unlock()
	for _, body := range control.bodies {
		assert.NotContains(t, string(body), sixtaPassword)
	}
}

func TestAFailedCollectionIsAnErrorResultAndNeverFailsTheBeat(t *testing.T) {
	uri := "postgres://postgres:" + sixtaPassword + "@orders-primary:5432/postgres"
	collector := &fakeCollector{err: errors.New("connect " + uri + " failed")}
	var logs bytes.Buffer
	work := []hub.Work{{ID: "wrk_1", Kind: hub.WorkSixtaCollect, Database: "pds.orders", Read: sixtainputs.ReadHealth}}

	_, beats := runSixta(t, work, []engine.Instance{postgresInstance(uri)},
		map[string]sixtainputs.Collector{"postgresql": collector}, slog.New(slog.NewTextHandler(&logs, nil)), hasResult("wrk_1"))

	result, _ := resultFor(beats, "wrk_1")
	assert.NotEmpty(t, result.Error)
	assert.Nil(t, result.Inputs)
	assert.NotContains(t, result.Error, sixtaPassword)
	assert.NotContains(t, logs.String(), sixtaPassword, "the log holds no credential")
	assert.GreaterOrEqual(t, len(beats), 2, "the agent keeps beating")
}

func TestACollectionThatCannotStartIsAnErrorResult(t *testing.T) {
	uri := "postgres://postgres:" + sixtaPassword + "@orders-primary:5432/postgres"
	mysql := postgresInstance(uri)
	mysql.ID, mysql.Name, mysql.Engine = "pds.legacy", "legacy", "mysql"

	for name, tc := range map[string]struct {
		database  string
		instances []engine.Instance
		contains  string
	}{
		"the database is not there":      {database: "pds.gone", instances: []engine.Instance{postgresInstance(uri)}, contains: "not found"},
		"the database has no connection": {database: "pds.orders", instances: []engine.Instance{postgresInstance("")}, contains: "connection"},
		"no collector for the engine":    {database: "pds.legacy", instances: []engine.Instance{mysql}, contains: "mysql"},
	} {
		t.Run(name, func(t *testing.T) {
			collector := &fakeCollector{}
			work := []hub.Work{{ID: "wrk_1", Kind: hub.WorkSixtaCollect, Database: tc.database, Read: sixtainputs.ReadHealth}}

			_, beats := runSixta(t, work, tc.instances,
				map[string]sixtainputs.Collector{"postgresql": collector}, silentLogger(), hasResult("wrk_1"))

			result, _ := resultFor(beats, "wrk_1")
			assert.Contains(t, result.Error, tc.contains)
			assert.Nil(t, result.Inputs)
			assert.NotContains(t, result.Error, sixtaPassword)
			assert.Empty(t, collector.connection, "nothing was connected to")
		})
	}
}

func TestAnAgentWithNoCollectorsAnswersEveryCollection(t *testing.T) {
	work := []hub.Work{{ID: "wrk_1", Kind: hub.WorkSixtaCollect, Database: "pds.orders", Read: sixtainputs.ReadHealth}}

	_, beats := runSixta(t, work, []engine.Instance{postgresInstance("postgres://postgres:x@h/postgres")},
		nil, silentLogger(), hasResult("wrk_1"))

	result, _ := resultFor(beats, "wrk_1")
	assert.NotEmpty(t, result.Error, "the hub stops holding an item the agent cannot run")
}

// Results share the heartbeat's body with instances and alerts, so a beat takes
// as many as fit and the rest wait for the next one.
func TestResultsThatDoNotFitThisBeatWaitForTheNextOne(t *testing.T) {
	uri := "postgres://postgres:" + sixtaPassword + "@orders-primary:5432/postgres"
	collector := &fakeCollector{inputs: func(read sixtainputs.Read) *sixtainputs.Inputs {
		return &sixtainputs.Inputs{Engine: "postgresql", Read: read, Outputs: []sixtainputs.Output{
			{Name: sixtainputs.OutputCatalogDDL, Status: sixtainputs.StatusOK, Text: strings.Repeat("x", sixtainputs.MaxInputsBytes-1) + "\n"},
		}}
	}}
	var work []hub.Work
	for _, id := range []string{"wrk_1", "wrk_2", "wrk_3", "wrk_4", "wrk_5"} {
		work = append(work, hub.Work{ID: id, Kind: hub.WorkSixtaCollect, Database: "pds.orders", Read: sixtainputs.ReadDigest})
	}

	control, beats := runSixta(t, work, []engine.Instance{postgresInstance(uri)},
		map[string]sixtainputs.Collector{"postgresql": collector}, silentLogger(),
		func(beats []hub.Heartbeat) bool {
			for _, id := range []string{"wrk_1", "wrk_2", "wrk_3", "wrk_4", "wrk_5"} {
				if _, at := resultFor(beats, id); at < 0 {
					return false
				}
			}

			return true
		})

	control.mu.Lock()
	for _, body := range control.bodies {
		assert.Less(t, len(body), 1<<20, "a beat stays inside the hub's body limit")
	}
	control.mu.Unlock()
	seen := map[string]int{}
	carrying := 0
	for _, beat := range beats {
		withInputs := 0
		for _, result := range beat.Results {
			seen[result.ID]++
			withInputs++
		}
		if withInputs > 0 {
			carrying++
		}
	}
	for id, n := range seen {
		assert.Equal(t, 1, n, "%s is sent once", id)
	}
	assert.GreaterOrEqual(t, carrying, 2, "five results of 256 KB cannot ride one beat")
}
