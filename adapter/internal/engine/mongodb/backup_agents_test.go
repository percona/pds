package mongodb_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/percona/pds/adapter/internal/client/kube"
	"github.com/percona/pds/adapter/internal/client/mongo"
	"github.com/percona/pds/adapter/internal/engine"
	"github.com/percona/pds/adapter/internal/engine/mongodb"
)

// serverState is what the operator's own object says about a database.
type serverState struct {
	state     string
	specSize  int64
	size      int64
	ready     int64
	setStatus string
}

type serverObjects struct {
	states map[string]serverState
	err    error
	reads  int
}

func (o *serverObjects) GetObject(_ context.Context, _ schema.GroupVersionResource, namespace, name string) (*unstructured.Unstructured, error) {
	o.reads++
	if o.err != nil {
		return nil, o.err
	}
	s, ok := o.states[namespace+"/"+name]
	if !ok {
		return nil, kube.ErrObjectNotFound
	}

	return &unstructured.Unstructured{Object: map[string]any{
		"spec": map[string]any{"replsets": []any{map[string]any{"name": "rs0", "size": s.specSize}}},
		"status": map[string]any{
			"state": s.state,
			"replsets": map[string]any{"rs0": map[string]any{
				"size": s.size, "ready": s.ready, "status": s.setStatus,
			}},
		},
	}}, nil
}

type clearCall struct {
	login mongo.Login
	age   time.Duration
}

type fakeClearer struct {
	deleted int
	err     error
	calls   []clearCall
}

func (f *fakeClearer) ClearStaleAgentStatuses(_ context.Context, login mongo.Login, age time.Duration) (int, error) {
	f.calls = append(f.calls, clearCall{login: login, age: age})

	return f.deleted, f.err
}

const memberAddr = "orders-rs0-0.orders-rs0.pds.svc.cluster.local:27017"

func mongoDatabase(name, phase string) engine.Instance {
	return engine.Instance{
		Name: name, Namespace: "pds", Engine: mongodb.EngineID,
		Status: engine.Status{Phase: phase},
		Connection: &engine.Connection{
			Username: "databaseAdmin",
			Members:  []string{memberAddr},
			URI:      "mongodb://databaseAdmin:p%40ss%3Aword@" + memberAddr + "/admin?replicaSet=rs0&ssl=false",
		},
	}
}

// stuck is a replica set shrunk to one member that is up and ready while the
// operator still says initializing.
var stuck = serverState{state: "initializing", specSize: 1, size: 1, ready: 1, setStatus: "ready"}

type clock struct{ now time.Time }

func (c *clock) Now() time.Time { return c.now }

func newSweeper(objects *serverObjects, clearer *fakeClearer) (*mongodb.BackupAgentSweeper, *clock) {
	c := &clock{now: time.Date(2026, 12, 4, 2, 0, 0, 0, time.UTC)}

	return mongodb.NewBackupAgentSweeper(objects, clearer, mongodb.WithSweepClock(c.Now)), c
}

func TestSweepClearsStaleStatusesOfADatabaseStuckAfterItsMembersWentDown(t *testing.T) {
	objects := &serverObjects{states: map[string]serverState{"pds/orders": stuck}}
	clearer := &fakeClearer{deleted: 2}
	sweeper, _ := newSweeper(objects, clearer)

	cleared, err := sweeper.Sweep(context.Background(), []engine.Instance{mongoDatabase("orders", engine.PhaseUpdating)})

	require.NoError(t, err)
	assert.Equal(t, map[string]int{"orders": 2}, cleared)
	require.Len(t, clearer.calls, 1)
	assert.Equal(t, 35*time.Second, clearer.calls[0].age)
	assert.Equal(t, mongo.Login{
		Members: []string{memberAddr}, Username: "databaseAdmin", Password: "p@ss:word", ReplicaSet: "rs0",
	}, clearer.calls[0].login)
}

// The provider reports every change as Provisioning, and only an agent that
// saw the database Ready calls it Updating. An agent that restarted while the
// database was stuck still has to clear it.
func TestSweepClearsADatabaseThatReadsProvisioningAfterTheAgentRestarted(t *testing.T) {
	objects := &serverObjects{states: map[string]serverState{"pds/orders": stuck}}
	clearer := &fakeClearer{deleted: 1}
	sweeper, _ := newSweeper(objects, clearer)

	cleared, err := sweeper.Sweep(context.Background(), []engine.Instance{mongoDatabase("orders", engine.PhaseProvisioning)})

	require.NoError(t, err)
	assert.Equal(t, map[string]int{"orders": 1}, cleared)
}

// The published connection of a replica set lists every member.
func TestSweepSignsInWithEveryMemberOfTheSet(t *testing.T) {
	members := []string{
		"orders-rs0-0.orders-rs0.pds.svc.cluster.local:27017",
		"orders-rs0-1.orders-rs0.pds.svc.cluster.local:27017",
		"orders-rs0-2.orders-rs0.pds.svc.cluster.local:27017",
	}
	item := mongoDatabase("orders", engine.PhaseUpdating)
	item.Connection.Members = members
	item.Connection.URI = "mongodb://databaseAdmin:s3cr3t@" + members[0] + "," + members[1] + "," + members[2] +
		"/admin?replicaSet=rs0&ssl=false"
	objects := &serverObjects{states: map[string]serverState{"pds/orders": stuck}}
	clearer := &fakeClearer{}
	sweeper, _ := newSweeper(objects, clearer)

	_, err := sweeper.Sweep(context.Background(), []engine.Instance{item})

	require.NoError(t, err)
	require.Len(t, clearer.calls, 1)
	assert.Equal(t, mongo.Login{Members: members, Username: "databaseAdmin", Password: "s3cr3t", ReplicaSet: "rs0"}, clearer.calls[0].login)
}

// An external MongoDB database publishes load balancer addresses and
// directConnection=true with no replicaSet query parameter. The agent runs
// inside the Kubernetes cluster, where a source-range allow list on a public
// load balancer blocks it, so it reaches the replica set's pods directly.
func TestSweepReachesInClusterPodsWhenThePublishedConnectionIsExternal(t *testing.T) {
	item := mongoDatabase("orders", engine.PhaseUpdating)
	item.Connection = &engine.Connection{
		Host:     "198.51.100.10",
		Port:     27017,
		Username: "databaseAdmin",
		Members:  []string{"198.51.100.10:27017", "198.51.100.11:27017", "198.51.100.12:27017"},
		URI:      "mongodb://databaseAdmin:s3cr3t@198.51.100.10:27017/admin?directConnection=true&ssl=false",
	}
	objects := &serverObjects{states: map[string]serverState{
		"pds/orders": {state: "initializing", specSize: 3, size: 3, ready: 3, setStatus: "ready"},
	}}
	clearer := &fakeClearer{deleted: 2}
	sweeper, _ := newSweeper(objects, clearer)

	cleared, err := sweeper.Sweep(context.Background(), []engine.Instance{item})

	require.NoError(t, err)
	assert.Equal(t, map[string]int{"orders": 2}, cleared)
	require.Len(t, clearer.calls, 1)
	assert.Equal(t, mongo.Login{
		Members: []string{
			"orders-rs0-0.orders-rs0.pds.svc.cluster.local:27017",
			"orders-rs0-1.orders-rs0.pds.svc.cluster.local:27017",
			"orders-rs0-2.orders-rs0.pds.svc.cluster.local:27017",
		},
		Username:   "databaseAdmin",
		Password:   "s3cr3t",
		ReplicaSet: "rs0",
	}, clearer.calls[0].login)
}

func TestSweepLeavesEveryOtherDatabaseAlone(t *testing.T) {
	cases := map[string]struct {
		item  engine.Instance
		state *serverState
	}{
		"another engine": {item: func() engine.Instance {
			i := mongoDatabase("orders", engine.PhaseUpdating)
			i.Engine = "mysql"

			return i
		}(), state: &stuck},
		"a ready database":          {item: mongoDatabase("orders", engine.PhaseReady), state: &stuck},
		"a database being deleted":  {item: mongoDatabase("orders", engine.PhaseDeleting), state: &stuck},
		"a failed database":         {item: mongoDatabase("orders", engine.PhaseFailed), state: &stuck},
		"a database restoring":      {item: mongoDatabase("orders", engine.PhaseRestoring), state: &stuck},
		"members still starting":    {item: mongoDatabase("orders", engine.PhaseUpdating), state: &serverState{state: "initializing", specSize: 3, size: 3, ready: 2, setStatus: "initializing"}},
		"a size not reached yet":    {item: mongoDatabase("orders", engine.PhaseUpdating), state: &serverState{state: "initializing", specSize: 1, size: 3, ready: 3, setStatus: "ready"}},
		"an operator that is ready": {item: mongoDatabase("orders", engine.PhaseUpdating), state: &serverState{state: "ready", specSize: 1, size: 1, ready: 1, setStatus: "ready"}},
		"no operator object":        {item: mongoDatabase("orders", engine.PhaseUpdating)},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			objects := &serverObjects{states: map[string]serverState{}}
			if tc.state != nil {
				objects.states["pds/orders"] = *tc.state
			}
			clearer := &fakeClearer{}
			sweeper, _ := newSweeper(objects, clearer)

			cleared, err := sweeper.Sweep(context.Background(), []engine.Instance{tc.item})

			require.NoError(t, err)
			assert.Empty(t, cleared)
			assert.Empty(t, clearer.calls)
		})
	}
}

func TestSweepDoesNotReadTheOperatorForAnotherEngineOrAReadyDatabase(t *testing.T) {
	objects := &serverObjects{states: map[string]serverState{}}
	sweeper, _ := newSweeper(objects, &fakeClearer{})
	mysql := mongoDatabase("billing", engine.PhaseUpdating)
	mysql.Engine = "mysql"

	_, err := sweeper.Sweep(context.Background(), []engine.Instance{mysql, mongoDatabase("orders", engine.PhaseReady)})

	require.NoError(t, err)
	assert.Zero(t, objects.reads)
}

func TestSweepBacksOffWhileTheDatabaseStaysStuck(t *testing.T) {
	objects := &serverObjects{states: map[string]serverState{"pds/orders": stuck}}
	clearer := &fakeClearer{}
	sweeper, c := newSweeper(objects, clearer)
	items := []engine.Instance{mongoDatabase("orders", engine.PhaseUpdating)}

	sweep := func() {
		_, err := sweeper.Sweep(context.Background(), items)
		require.NoError(t, err)
	}

	sweep()
	require.Len(t, clearer.calls, 1)

	c.now = c.now.Add(30 * time.Second)
	sweep()
	assert.Len(t, clearer.calls, 1, "a second attempt waits a minute")

	c.now = c.now.Add(31 * time.Second)
	sweep()
	assert.Len(t, clearer.calls, 2)

	c.now = c.now.Add(time.Minute + time.Second)
	sweep()
	assert.Len(t, clearer.calls, 2, "the wait doubles")

	c.now = c.now.Add(time.Minute)
	sweep()
	assert.Len(t, clearer.calls, 3)

	c.now = c.now.Add(24 * time.Hour)
	sweep()
	assert.Len(t, clearer.calls, 4)
	c.now = c.now.Add(8*time.Minute + time.Second)
	sweep()
	assert.Len(t, clearer.calls, 5)
	c.now = c.now.Add(15*time.Minute + time.Second)
	sweep()
	assert.Len(t, clearer.calls, 6, "the wait stops growing at fifteen minutes")
}

func TestSweepStartsOverOnceTheDatabaseIsReady(t *testing.T) {
	objects := &serverObjects{states: map[string]serverState{"pds/orders": stuck}}
	clearer := &fakeClearer{}
	sweeper, _ := newSweeper(objects, clearer)

	_, err := sweeper.Sweep(context.Background(), []engine.Instance{mongoDatabase("orders", engine.PhaseUpdating)})
	require.NoError(t, err)
	_, err = sweeper.Sweep(context.Background(), []engine.Instance{mongoDatabase("orders", engine.PhaseReady)})
	require.NoError(t, err)
	_, err = sweeper.Sweep(context.Background(), []engine.Instance{mongoDatabase("orders", engine.PhaseUpdating)})
	require.NoError(t, err)

	assert.Len(t, clearer.calls, 2)
}

func TestSweepReportsAFailureWithoutThePasswordAndBacksOff(t *testing.T) {
	objects := &serverObjects{states: map[string]serverState{"pds/orders": stuck}}
	clearer := &fakeClearer{err: errors.New("auth error: AuthenticationFailed")}
	sweeper, _ := newSweeper(objects, clearer)
	items := []engine.Instance{mongoDatabase("orders", engine.PhaseUpdating)}

	_, err := sweeper.Sweep(context.Background(), items)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "orders")
	assert.NotContains(t, err.Error(), "p@ss:word")
	assert.NotContains(t, err.Error(), "p%40ss")

	_, err = sweeper.Sweep(context.Background(), items)
	require.NoError(t, err)
	assert.Len(t, clearer.calls, 1)
}

func TestSweepReportsAnOperatorReadFailure(t *testing.T) {
	objects := &serverObjects{err: errors.New("forbidden")}
	clearer := &fakeClearer{}
	sweeper, _ := newSweeper(objects, clearer)

	_, err := sweeper.Sweep(context.Background(), []engine.Instance{mongoDatabase("orders", engine.PhaseUpdating)})

	require.Error(t, err)
	assert.Empty(t, clearer.calls)
}

func TestSweepNeedsTheDatabasesLogin(t *testing.T) {
	objects := &serverObjects{states: map[string]serverState{"pds/orders": stuck}}
	clearer := &fakeClearer{}
	sweeper, _ := newSweeper(objects, clearer)
	noConnection := mongoDatabase("orders", engine.PhaseUpdating)
	noConnection.Connection = nil
	noPassword := mongoDatabase("billing", engine.PhaseUpdating)
	noPassword.Connection.URI = "mongodb://databaseAdmin@" + memberAddr + "/admin?replicaSet=rs0&ssl=false"
	objects.states["pds/billing"] = stuck

	_, err := sweeper.Sweep(context.Background(), []engine.Instance{noConnection, noPassword})

	require.Error(t, err)
	assert.Empty(t, clearer.calls)
}
