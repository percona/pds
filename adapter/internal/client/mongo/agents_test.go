package mongo

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/v2/bson"
)

// fakeSession is one database's admin.pbmAgents held in memory. It deletes
// the way the server does for {hb: {$lt: cutoff}}.
type fakeSession struct {
	now        bson.Timestamp
	timeErr    error
	deleteErr  error
	heartbeats map[string]bson.Timestamp
	closed     bool
	deletes    int
}

func (s *fakeSession) logicalTime(context.Context) (bson.Timestamp, error) {
	return s.now, s.timeErr
}

func (s *fakeSession) deleteHeartbeatsBefore(_ context.Context, cutoff bson.Timestamp) (int64, error) {
	s.deletes++
	if s.deleteErr != nil {
		return 0, s.deleteErr
	}
	var n int64
	for node, hb := range s.heartbeats {
		if hb.Compare(cutoff) < 0 {
			delete(s.heartbeats, node)
			n++
		}
	}

	return n, nil
}

func (s *fakeSession) close(context.Context) error {
	s.closed = true

	return nil
}

func clientWith(s *fakeSession, dialErr error) (*Client, *Login) {
	var dialed Login
	c := &Client{dial: func(_ context.Context, login Login) (session, error) {
		dialed = login
		if dialErr != nil {
			return nil, dialErr
		}

		return s, nil
	}}

	return c, &dialed
}

var login = Login{
	Members:    []string{"orders-rs0-0.orders-rs0.pds.svc.cluster.local:27017"},
	Username:   "databaseAdmin",
	Password:   "s3cr3t-pass",
	ReplicaSet: "rs0",
}

func TestClearStaleAgentStatusesDeletesOnlyHeartbeatsOlderThanTheAgeByTheReplicaSetsClock(t *testing.T) {
	const now = 1_796_350_000
	s := &fakeSession{
		now: bson.Timestamp{T: now, I: 4},
		heartbeats: map[string]bson.Timestamp{
			"rs0-0 fresh":             {T: now - 5, I: 1},
			"rs0-1 removed member":    {T: now - 400, I: 1},
			"rs0-2 just past the age": {T: now - 36, I: 1},
			"rs0-3 at the age":        {T: now - 35, I: 4},
		},
	}
	c, dialed := clientWith(s, nil)

	deleted, err := c.ClearStaleAgentStatuses(context.Background(), login, 35*time.Second)

	require.NoError(t, err)
	assert.Equal(t, 2, deleted)
	assert.Contains(t, s.heartbeats, "rs0-0 fresh")
	assert.Contains(t, s.heartbeats, "rs0-3 at the age")
	assert.NotContains(t, s.heartbeats, "rs0-1 removed member")
	assert.Equal(t, login, *dialed)
	assert.True(t, s.closed)
}

func TestClearStaleAgentStatusesDeletesNothingWithoutTheReplicaSetsTime(t *testing.T) {
	s := &fakeSession{timeErr: errors.New("the reply carries no time")}
	c, _ := clientWith(s, nil)

	_, err := c.ClearStaleAgentStatuses(context.Background(), login, 35*time.Second)

	require.Error(t, err)
	assert.Zero(t, s.deletes)
	assert.True(t, s.closed)
}

func TestClearStaleAgentStatusesRefusesAReplicaSetTimeYoungerThanTheAge(t *testing.T) {
	s := &fakeSession{now: bson.Timestamp{T: 20, I: 1}}
	c, _ := clientWith(s, nil)

	_, err := c.ClearStaleAgentStatuses(context.Background(), login, 35*time.Second)

	require.Error(t, err)
	assert.Zero(t, s.deletes)
}

func TestClearStaleAgentStatusesKeepsThePasswordOutOfErrors(t *testing.T) {
	c, _ := clientWith(nil, errors.New("auth error: unable to authenticate"))

	_, err := c.ClearStaleAgentStatuses(context.Background(), login, 35*time.Second)

	require.Error(t, err)
	assert.NotContains(t, err.Error(), login.Password)

	s := &fakeSession{now: bson.Timestamp{T: 1_000, I: 1}, deleteErr: errors.New("not authorized on admin")}
	c, _ = clientWith(s, nil)
	_, err = c.ClearStaleAgentStatuses(context.Background(), login, 35*time.Second)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), login.Password)
	assert.True(t, s.closed)
}

func TestClearStaleAgentStatusesRefusesALoginWithNoMembers(t *testing.T) {
	c, _ := clientWith(&fakeSession{}, nil)

	_, err := c.ClearStaleAgentStatuses(context.Background(), Login{Username: "databaseAdmin", Password: "x"}, 35*time.Second)

	require.Error(t, err)
}

// The filter is the one PBM's own garbage collection sends.
func TestStaleFilterMatchesHeartbeatsBeforeTheCutoff(t *testing.T) {
	cutoff := bson.Timestamp{T: 100, I: 2}

	assert.Equal(t, bson.D{{Key: "hb", Value: bson.D{{Key: "$lt", Value: cutoff}}}}, staleFilter(cutoff))
}

func TestLogicalTimeIsReadFromTheHelloReply(t *testing.T) {
	want := bson.Timestamp{T: 1_796_350_000, I: 3}
	raw, err := bson.Marshal(bson.D{
		{Key: "isWritablePrimary", Value: true},
		{Key: "$clusterTime", Value: bson.D{{Key: "clusterTime", Value: want}}}, // allow-legacy-name: MongoDB's reply field
	})
	require.NoError(t, err)

	got, err := logicalTimeOf(raw)

	require.NoError(t, err)
	assert.Equal(t, want, got)

	raw, err = bson.Marshal(bson.D{{Key: "isWritablePrimary", Value: true}})
	require.NoError(t, err)
	_, err = logicalTimeOf(raw)
	require.Error(t, err)
}

// A real dial to an address nothing listens on fails within the client's own
// bounds and says nothing of the password.
func TestDialFailureIsBoundedAndCarriesNoPassword(t *testing.T) {
	c := New(WithServerSelectionTimeout(200 * time.Millisecond))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	start := time.Now()
	_, err := c.ClearStaleAgentStatuses(ctx, Login{
		Members: []string{"127.0.0.1:1"}, Username: "databaseAdmin", Password: "s3cr3t-pass", ReplicaSet: "rs0",
	}, 35*time.Second)

	require.Error(t, err)
	assert.Less(t, time.Since(start), 5*time.Second)
	assert.NotContains(t, err.Error(), "s3cr3t-pass")
}

// A Login printed by mistake shows where it signs in and never the password.
func TestLoginPrintsWithoutThePassword(t *testing.T) {
	for _, format := range []string{"%v", "%+v", "%s", "%#v"} {
		out := fmt.Sprintf(format, login)
		assert.NotContains(t, out, login.Password, format)
	}
	assert.Contains(t, fmt.Sprintf("%v", login), "databaseAdmin")
}
