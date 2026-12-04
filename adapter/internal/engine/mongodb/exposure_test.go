package mongodb_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/percona/pds/adapter/internal/client/everest"
	"github.com/percona/pds/adapter/internal/engine"
	"github.com/percona/pds/adapter/internal/engine/mongodb"
	"github.com/percona/pds/adapter/internal/engine/oe"
)

// exposedMongo is a ready replica set of three members whose engine Service
// asks for a load balancer, as the hub writes it for the given exposure.
func exposedMongo(exposure engine.Exposure) everest.Instance {
	in := mongoInstance("orders", 3, everest.InstanceStatus{
		Phase: everest.PhaseReady, Components: replicas(3, 3),
		ConnectionSecretRef: &everest.ObjectRef{Name: "orders-conn"},
	})
	eng := in.EngineComponent()
	eng.Service = oe.LoadBalancerServiceFor(exposure, "")
	in.SetEngineComponent(eng)

	return in
}

func listWithConnection(t *testing.T, in everest.Instance, conn *everest.Connection) engine.Instance {
	t.Helper()

	got, err := mongodb.New(&fakeEverest{instances: []everest.Instance{in}, connection: conn}).List(context.Background())
	require.NoError(t, err)
	require.Len(t, got, 1)

	return got[0]
}

// The operator publishes the member load balancers' addresses once each has
// one. The members still advertise their in-cluster names, so a driver that
// looks for the replica set from outside is sent to addresses it cannot
// resolve, and the string talks to one member directly instead.
func TestAnExternalMongoDBConnectsToOneMemberDirectly(t *testing.T) {
	got := listWithConnection(t, exposedMongo(engine.Exposure{External: true, SourceRanges: []string{"203.0.113.0/24"}}),
		&everest.Connection{
			Host:     "198.51.100.10:27017,198.51.100.11:27017,198.51.100.12:27017",
			Port:     27017,
			Username: "databaseAdmin",
			Password: "s3cr3t",
		})

	assert.Equal(t, engine.VisibilityPublic, got.Exposure.Visibility())
	assert.Equal(t, "198.51.100.10", got.Exposure.Address)
	require.NotNil(t, got.Connection)
	assert.Equal(t, []string{"198.51.100.10:27017", "198.51.100.11:27017", "198.51.100.12:27017"}, got.Connection.Members)
	assert.Equal(t, "mongodb://databaseAdmin:s3cr3t@198.51.100.10:27017/admin?directConnection=true&ssl=false",
		got.Connection.URI)
	assert.Empty(t, got.Connection.ServiceName, "a load balancer has no Service to forward")
}

// Until every member's load balancer has an address the operator publishes
// the in-cluster names, and the database is not reachable from outside yet.
func TestAnExternalMongoDBWithInClusterNamesHasNoAddressYet(t *testing.T) {
	got := listWithConnection(t, exposedMongo(engine.Exposure{External: true, Private: true}), &everest.Connection{
		Host:     "orders-rs0-0.orders-rs0.pds.svc.cluster.local:27017,orders-rs0-1.orders-rs0.pds.svc.cluster.local:27017",
		Port:     27017,
		Username: "databaseAdmin",
		Password: "s3cr3t",
	})

	assert.Equal(t, engine.VisibilityPrivate, got.Exposure.Visibility())
	assert.Empty(t, got.Exposure.Address)
	require.NotNil(t, got.Connection)
	assert.Contains(t, got.Connection.URI, "replicaSet=rs0")
	assert.NotContains(t, got.Connection.URI, "directConnection")
}
