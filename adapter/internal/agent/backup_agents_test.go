package agent_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/percona/pds/adapter/internal/agent"
	"github.com/percona/pds/adapter/internal/engine"
	"github.com/percona/pds/adapter/internal/hub"
)

// The pass signs in with the login the listed database carries, and that login
// still never reaches the hub.
func TestBeatHandsTheBackupAgentPassTheLoginButNotTheHub(t *testing.T) {
	uri := "mongodb://databaseAdmin:s3cr3t@orders-rs0-0.orders-rs0.pds.svc.cluster.local:27017/admin?replicaSet=rs0&ssl=false"
	dbs := &listStub{instances: []engine.Instance{{
		Name: "orders", Namespace: "pds", Engine: "mongodb",
		Status:     engine.Status{Phase: engine.PhaseUpdating},
		Connection: &engine.Connection{Username: "databaseAdmin", URI: uri},
	}}}

	beats := make(chan []byte, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		select {
		case beats <- body:
		default:
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)

	swept := make(chan []engine.Instance, 4)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() {
		_ = agent.Run(ctx, agent.Options{
			HubURL:      srv.URL,
			Environment: "spoke-a",
			Namespace:   "pds",
			Interval:    time.Hour,
			Databases:   dbs,
			BackupAgents: func(_ context.Context, items []engine.Instance) (map[string]int, error) {
				swept <- items

				return nil, nil
			},
		})
	}()

	items := <-swept
	require.Len(t, items, 1)
	require.NotNil(t, items[0].Connection)
	assert.Equal(t, uri, items[0].Connection.URI)

	body := <-beats
	assert.NotContains(t, string(body), "s3cr3t")
	var beat hub.Heartbeat
	require.NoError(t, json.Unmarshal(body, &beat))
	require.Len(t, beat.Instances, 1)
}
