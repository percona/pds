package managed_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/percona/pds/adapter/internal/auth"
	"github.com/percona/pds/adapter/internal/client/aws"
	"github.com/percona/pds/adapter/internal/managed"
	"github.com/percona/pds/adapter/internal/store"
)

type memoryRecords struct {
	rows    map[string]store.ManagedEnvironment
	removed []string
}

func (m *memoryRecords) Create(_ context.Context, in store.NewManagedEnvironment, _ time.Time) (store.ManagedEnvironment, error) {
	if m.rows == nil {
		m.rows = map[string]store.ManagedEnvironment{}
	}
	if _, dup := m.rows[in.Name]; dup {
		return store.ManagedEnvironment{}, store.ErrManagedEnvironmentExists
	}
	row := store.ManagedEnvironment{
		ID: in.ID, TeamID: in.TeamID, Name: in.Name, ConnectionID: in.ConnectionID, Region: in.Region,
		NodeType: in.NodeType, NodeCount: in.NodeCount, CapacityType: in.CapacityType,
	}
	m.rows[in.Name] = row

	return row, nil
}

func (m *memoryRecords) Remove(_ context.Context, _ uint, name string) error {
	m.removed = append(m.removed, name)
	delete(m.rows, name)

	return nil
}

type fakeVerifier struct {
	conn store.CloudConnection
	err  error
	ids  []string
}

func (f *fakeVerifier) Verify(_ context.Context, _ auth.Scope, id string) (store.CloudConnection, error) {
	f.ids = append(f.ids, id)

	return f.conn, f.err
}

// fakeOfferings answers which node types a region offers: all of them unless
// missing names one, and an error when err is set.
type fakeOfferings struct {
	missing map[string]bool
	err     error
	asked   []string
	targets []aws.Target
}

func (f *fakeOfferings) NodeTypeOffered(_ context.Context, t aws.Target, nodeType string) (bool, error) {
	f.asked = append(f.asked, nodeType)
	f.targets = append(f.targets, t)
	if f.err != nil {
		return false, f.err
	}

	return !f.missing[nodeType], nil
}

type fakeRuns struct {
	started []string
	err     error
}

func (f *fakeRuns) Start(_ context.Context, team uint, environment, kind string) (store.ProvisioningRun, error) {
	f.started = append(f.started, kind+"/"+environment)

	return store.ProvisioningRun{ID: 7, TeamID: team, Environment: environment, Kind: kind, Status: store.RunQueued}, f.err
}

func newCreator(conn store.CloudConnection) (*managed.Creator, *memoryRecords, *fakeVerifier, *fakeRuns) {
	c, records, verifier, _, runs := newSizedCreator(conn)

	return c, records, verifier, runs
}

func newSizedCreator(conn store.CloudConnection) (*managed.Creator, *memoryRecords, *fakeVerifier, *fakeOfferings, *fakeRuns) {
	records, verifier, offerings, runs := &memoryRecords{}, &fakeVerifier{conn: conn}, &fakeOfferings{}, &fakeRuns{}

	return managed.NewCreator(records, verifier, offerings, runs, managed.CreatorSettings{
		OutgoingCIDRs: []string{"203.0.113.7/32"}, ChartVersion: "0.1.0", ImageRepository: "ghcr.io/percona/pds-adapter",
	}), records, verifier, offerings, runs
}

var readyConnection = store.CloudConnection{ID: "aaaaaaaaaaaa", AccountID: "111122223333", State: store.CloudReady, AllowedRegions: []string{"eu-west-1"}}

var scope = auth.Scope{UserID: 3, Team: auth.Team{ID: 9}}

func TestCreateChecksTheConnectionThenRecordsAndStartsTheRun(t *testing.T) {
	c, records, verifier, runs := newCreator(readyConnection)

	got, err := c.Create(t.Context(), scope, managed.CreateInput{ConnectionID: "aaaaaaaaaaaa", Name: "orders", Region: "eu-west-1"})
	require.NoError(t, err)

	assert.Equal(t, []string{"aaaaaaaaaaaa"}, verifier.ids, "the check runs before every create")
	assert.Regexp(t, `^[0-9a-f]{12}$`, got.Environment.ID)
	assert.Equal(t, "eu-west-1", records.rows["orders"].Region)
	assert.Equal(t, []string{"create/orders"}, runs.started)
	assert.Equal(t, uint(7), got.Run.ID)
}

func TestCreateAcceptsAnyRegionWhenTheConnectionAllowsAll(t *testing.T) {
	everyRegion := readyConnection
	everyRegion.AllowedRegions = []string{"*"}
	c, records, _, runs := newCreator(everyRegion)

	_, err := c.Create(t.Context(), scope, managed.CreateInput{ConnectionID: "aaaaaaaaaaaa", Name: "orders", Region: "us-west-2"})
	require.NoError(t, err)

	assert.Equal(t, "us-west-2", records.rows["orders"].Region)
	assert.Equal(t, []string{"create/orders"}, runs.started)
}

func TestCreateRefusesBeforeAnythingIsBuilt(t *testing.T) {
	notReady := readyConnection
	notReady.State = store.CloudUnreachable
	everyRegion := readyConnection
	everyRegion.AllowedRegions = []string{"*"}
	input := managed.CreateInput{ConnectionID: "aaaaaaaaaaaa", Name: "orders", Region: "eu-west-1"}

	tests := []struct {
		name   string
		mutate func(*managed.CreatorSettings, *managed.CreateInput)
		conn   store.CloudConnection
		want   error
	}{
		{"no declared outgoing addresses", func(s *managed.CreatorSettings, _ *managed.CreateInput) { s.OutgoingCIDRs = nil }, readyConnection, managed.ErrUnavailable},
		{"no published chart", func(s *managed.CreatorSettings, _ *managed.CreateInput) { s.ChartVersion = "" }, readyConnection, managed.ErrUnavailable},
		{"a name that is not an environment name", func(_ *managed.CreatorSettings, in *managed.CreateInput) { in.Name = "Not Valid" }, readyConnection, managed.ErrInvalid},
		{"a region the connection does not allow", func(_ *managed.CreatorSettings, in *managed.CreateInput) { in.Region = "us-east-1" }, readyConnection, managed.ErrInvalid},
		{"a region that is not a region name, through a connection that allows all", func(_ *managed.CreatorSettings, in *managed.CreateInput) { in.Region = "*" }, everyRegion, managed.ErrInvalid},
		{"a connection that is not ready", nil, notReady, managed.ErrConnectionNotReady},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, records, _, runs := newCreator(tt.conn)
			settings := managed.CreatorSettings{OutgoingCIDRs: []string{"203.0.113.7/32"}, ChartVersion: "0.1.0", ImageRepository: "img"}
			in := input
			if tt.mutate != nil {
				tt.mutate(&settings, &in)
				c = managed.NewCreator(records, &fakeVerifier{conn: tt.conn}, &fakeOfferings{}, runs, settings)
			}

			_, err := c.Create(t.Context(), scope, in)
			require.ErrorIs(t, err, tt.want)
			assert.Empty(t, records.rows)
			assert.Empty(t, runs.started)
		})
	}
}

func TestCreateKeepsAnotherTeamsConnectionNotFound(t *testing.T) {
	c, _, verifier, _ := newCreator(readyConnection)
	verifier.err = store.ErrCloudConnectionUnknown

	_, err := c.Create(t.Context(), scope, managed.CreateInput{ConnectionID: "bbbbbbbbbbbb", Name: "orders", Region: "eu-west-1"})
	require.ErrorIs(t, err, store.ErrCloudConnectionUnknown)
}

func TestCreateRefusesADuplicateNameInTheTeam(t *testing.T) {
	c, _, _, _ := newCreator(readyConnection)
	in := managed.CreateInput{ConnectionID: "aaaaaaaaaaaa", Name: "orders", Region: "eu-west-1"}
	_, err := c.Create(t.Context(), scope, in)
	require.NoError(t, err)

	_, err = c.Create(t.Context(), scope, in)
	require.ErrorIs(t, err, store.ErrManagedEnvironmentExists)
}

func TestCreateForgetsTheRecordWhenTheRunCannotStart(t *testing.T) {
	c, records, _, runs := newCreator(readyConnection)
	runs.err = errors.New("database down")

	_, err := c.Create(t.Context(), scope, managed.CreateInput{ConnectionID: "aaaaaaaaaaaa", Name: "orders", Region: "eu-west-1"})
	require.Error(t, err)
	assert.Empty(t, records.rows, "a name is not held by an environment that was never started")
}

func sized(nodeType string, count *int) managed.CreateInput {
	return managed.CreateInput{ConnectionID: "aaaaaaaaaaaa", Name: "orders", Region: "eu-west-1", NodeType: nodeType, NodeCount: count}
}

func capacity(capacityType string) managed.CreateInput {
	return managed.CreateInput{ConnectionID: "aaaaaaaaaaaa", Name: "orders", Region: "eu-west-1", CapacityType: capacityType}
}

func TestCreateRecordsTheChosenSizeAfterAskingAWSAboutTheType(t *testing.T) {
	c, records, _, offerings, runs := newSizedCreator(readyConnection)

	got, err := c.Create(t.Context(), scope, sized("m6i.large", new(5)))
	require.NoError(t, err)

	assert.Equal(t, "m6i.large", records.rows["orders"].NodeType)
	assert.Equal(t, 5, records.rows["orders"].NodeCount)
	assert.Equal(t, "m6i.large", got.Environment.NodeType)
	assert.Equal(t, []string{"m6i.large"}, offerings.asked)
	require.Len(t, offerings.targets, 1)
	assert.Equal(t, "eu-west-1", offerings.targets[0].Region)
	assert.Equal(t, aws.RoleARN("111122223333", "aaaaaaaaaaaa", "control-plane"), offerings.targets[0].RoleARN, "asked as the connection's role")
	assert.Equal(t, []string{"create/orders"}, runs.started)
}

func TestCreateWithNoSizeRecordsTheDefaultAndAsksAWSNothing(t *testing.T) {
	c, records, _, offerings, _ := newSizedCreator(readyConnection)

	_, err := c.Create(t.Context(), scope, sized("", nil))
	require.NoError(t, err)

	assert.Equal(t, store.DefaultNodeType, records.rows["orders"].NodeType)
	assert.Equal(t, store.DefaultNodeCount, records.rows["orders"].NodeCount)
	assert.Empty(t, offerings.asked, "a create with no size behaves as it did before sizes existed")
}

func TestCreateRecordsTheCapacityTypeAndAsksAWSNothingForIt(t *testing.T) {
	for _, want := range []string{"ON_DEMAND", "SPOT"} {
		t.Run(want, func(t *testing.T) {
			c, records, _, offerings, runs := newSizedCreator(readyConnection)

			got, err := c.Create(t.Context(), scope, capacity(want))
			require.NoError(t, err)

			assert.Equal(t, want, records.rows["orders"].CapacityType)
			assert.Equal(t, want, got.Environment.CapacityType)
			assert.Empty(t, offerings.asked, "the offering check is the same for both capacity types")
			assert.Equal(t, []string{"create/orders"}, runs.started)
		})
	}
}

func TestCreateWithNoCapacityTypeRecordsOnDemand(t *testing.T) {
	c, records, _, _, _ := newSizedCreator(readyConnection)

	_, err := c.Create(t.Context(), scope, capacity(""))
	require.NoError(t, err)

	assert.Equal(t, store.DefaultCapacityType, records.rows["orders"].CapacityType)
	assert.Equal(t, "ON_DEMAND", records.rows["orders"].CapacityType)
}

func TestCreateFillsTheHalfOfTheSizeThatIsLeftOut(t *testing.T) {
	t.Run("a count alone keeps the default type", func(t *testing.T) {
		c, records, _, offerings, _ := newSizedCreator(readyConnection)

		_, err := c.Create(t.Context(), scope, sized("", new(8)))
		require.NoError(t, err)

		assert.Equal(t, store.DefaultNodeType, records.rows["orders"].NodeType)
		assert.Equal(t, 8, records.rows["orders"].NodeCount)
		assert.Empty(t, offerings.asked)
	})
	t.Run("a type alone keeps the default count", func(t *testing.T) {
		c, records, _, _, _ := newSizedCreator(readyConnection)

		_, err := c.Create(t.Context(), scope, sized("t3.xlarge", nil))
		require.NoError(t, err)

		assert.Equal(t, "t3.xlarge", records.rows["orders"].NodeType)
		assert.Equal(t, store.DefaultNodeCount, records.rows["orders"].NodeCount)
	})
}

func TestCreateAcceptsEveryCuratedTypeAndTheEdgesOfTheCountRange(t *testing.T) {
	for _, nodeType := range managed.NodeTypes {
		for _, count := range []int{managed.MinNodeCount, managed.MaxNodeCount} {
			c, _, _, _, _ := newSizedCreator(readyConnection)

			_, err := c.Create(t.Context(), scope, sized(nodeType, &count))

			require.NoError(t, err, "%d x %s", count, nodeType)
		}
	}
}

func TestCreateRefusesABadSizeBeforeCallingAWS(t *testing.T) {
	tests := []struct {
		name  string
		input managed.CreateInput
		want  error
	}{
		{"a type that is not on the list", sized("m6i.16xlarge", nil), managed.ErrNodeType},
		{"a Graviton type", sized("m7g.xlarge", nil), managed.ErrNodeType},
		{"a type with the wrong case", sized("M6I.XLARGE", nil), managed.ErrNodeType},
		{"a type with a trailing space", sized("m6i.large ", nil), managed.ErrNodeType},
		{"two nodes", sized("", new(2)), managed.ErrNodeCount},
		{"thirteen nodes", sized("", new(13)), managed.ErrNodeCount},
		{"zero nodes", sized("", new(0)), managed.ErrNodeCount},
		{"a negative count", sized("", new(-3)), managed.ErrNodeCount},
		{"a capacity type that does not exist", capacity("RESERVED"), managed.ErrCapacityType},
		{"a capacity type with the wrong case", capacity("spot"), managed.ErrCapacityType},
		{"a capacity type with a trailing space", capacity("SPOT "), managed.ErrCapacityType},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, records, verifier, offerings, runs := newSizedCreator(readyConnection)

			_, err := c.Create(t.Context(), scope, tt.input)

			require.ErrorIs(t, err, tt.want)
			assert.Empty(t, verifier.ids, "the shape is checked before any call to AWS")
			assert.Empty(t, offerings.asked)
			assert.Empty(t, records.rows)
			assert.Empty(t, runs.started)
		})
	}
}

func TestCreateRefusesATypeTheRegionDoesNotOfferAndNamesBoth(t *testing.T) {
	c, records, _, offerings, runs := newSizedCreator(readyConnection)
	offerings.missing = map[string]bool{"r7i.xlarge": true}

	_, err := c.Create(t.Context(), scope, sized("r7i.xlarge", nil))

	var notOffered *managed.NotOfferedError
	require.ErrorAs(t, err, &notOffered)
	assert.Equal(t, "r7i.xlarge", notOffered.NodeType)
	assert.Equal(t, "eu-west-1", notOffered.Region)
	assert.Empty(t, records.rows, "nothing is recorded before AWS agrees")
	assert.Empty(t, runs.started)
}

func TestCreateRefusesWhenAWSCannotSayWhetherTheTypeIsOffered(t *testing.T) {
	c, records, _, offerings, runs := newSizedCreator(readyConnection)
	cause := errors.New("throttled")
	offerings.err = cause

	_, err := c.Create(t.Context(), scope, sized("m6i.large", nil))

	require.ErrorIs(t, err, managed.ErrOfferingUnknown)
	require.ErrorIs(t, err, cause, "the cause stays for the log")
	assert.Empty(t, records.rows)
	assert.Empty(t, runs.started)
}
