// Package mongo is the adapter's one connection into a customer's MongoDB
// database. It does a single thing: delete the backup agent statuses that
// stopped reporting, the cleanup the backup tool does itself only while a
// backup runs.
package mongo

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	driver "go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

const (
	// adminDatabase holds the backup tool's collections and the user the
	// adapter signs in as.
	adminDatabase = "admin"
	// agentsCollection is where every backup agent writes its heartbeat.
	agentsCollection = "pbmAgents"

	defaultServerSelectionTimeout = 10 * time.Second
	defaultConnectTimeout         = 5 * time.Second
	// operationTimeout bounds the whole sign in, read and delete.
	operationTimeout = 30 * time.Second
)

// Login is how the adapter reaches one replica set. The password is used to
// sign in and never put in an error.
type Login struct {
	Members    []string
	Username   string
	Password   string
	ReplicaSet string
}

// String names the user and the members, never the password.
func (l Login) String() string {
	return fmt.Sprintf("%s@%s/%s", l.Username, strings.Join(l.Members, ","), l.ReplicaSet)
}

// GoString keeps %#v from printing the password too.
func (l Login) GoString() string { return "mongo.Login{" + l.String() + "}" }

// session is one signed in connection to a replica set's primary.
type session interface {
	logicalTime(ctx context.Context) (bson.Timestamp, error)
	deleteHeartbeatsBefore(ctx context.Context, cutoff bson.Timestamp) (int64, error)
	close(ctx context.Context) error
}

// Client dials a replica set for each call and closes it again.
type Client struct {
	dial func(ctx context.Context, login Login) (session, error)
}

// Option changes how a Client dials.
type Option func(*dialer)

type dialer struct {
	serverSelection time.Duration
}

// WithServerSelectionTimeout bounds how long a dial waits for the primary.
func WithServerSelectionTimeout(d time.Duration) Option {
	return func(o *dialer) { o.serverSelection = d }
}

// New returns a Client that dials with the driver.
func New(opts ...Option) *Client {
	d := &dialer{serverSelection: defaultServerSelectionTimeout}
	for _, opt := range opts {
		opt(d)
	}

	return &Client{dial: d.dial}
}

// ClearStaleAgentStatuses deletes the backup agent statuses whose heartbeat is
// more than age behind the replica set's cluster time, and returns how many it
// deleted. It is the rule the backup tool's own garbage collection applies, so
// an agent that is still reporting is never touched: it rewrites its status
// every few seconds. Nothing else in the database is read or written.
func (c *Client) ClearStaleAgentStatuses(ctx context.Context, login Login, age time.Duration) (int, error) {
	if len(login.Members) == 0 {
		return 0, errors.New("the database names no member to connect to")
	}

	ctx, cancel := context.WithTimeout(ctx, operationTimeout)
	defer cancel()

	s, err := c.dial(ctx, login)
	if err != nil {
		return 0, fmt.Errorf("connect to replica set %s: %w", login.ReplicaSet, err)
	}
	defer func() { _ = s.close(ctx) }()

	now, err := s.logicalTime(ctx)
	if err != nil {
		return 0, fmt.Errorf("read the cluster time: %w", err)
	}
	seconds := uint32(age / time.Second)
	if now.T <= seconds {
		return 0, fmt.Errorf("the cluster time %d is younger than %s", now.T, age)
	}

	deleted, err := s.deleteHeartbeatsBefore(ctx, bson.Timestamp{T: now.T - seconds, I: now.I})
	if err != nil {
		return 0, fmt.Errorf("delete stale backup agent statuses: %w", err)
	}

	return int(deleted), nil
}

// staleFilter matches the statuses whose heartbeat is before cutoff. A status
// with no heartbeat does not match, as in the backup tool's own cleanup.
func staleFilter(cutoff bson.Timestamp) bson.D {
	return bson.D{{Key: "hb", Value: bson.D{{Key: "$lt", Value: cutoff}}}}
}

// logicalTimeOf reads the replica set's cluster time from a hello reply. The
// backup agents stamp their heartbeats with it, so it is the clock the age is
// measured on, not this process's.
func logicalTimeOf(reply bson.Raw) (bson.Timestamp, error) {
	// MongoDB's own reply field names, not a connected environment.
	value, err := reply.LookupErr("$clusterTime", "clusterTime") // allow-legacy-name
	if err != nil {
		return bson.Timestamp{}, errors.New("the reply carries no cluster time")
	}
	t, i, ok := value.TimestampOK()
	if !ok {
		return bson.Timestamp{}, errors.New("the cluster time is not a timestamp")
	}

	return bson.Timestamp{T: t, I: i}, nil
}

func (d *dialer) dial(ctx context.Context, login Login) (session, error) {
	opts := options.Client().
		SetHosts(login.Members).
		SetAuth(options.Credential{AuthSource: adminDatabase, Username: login.Username, Password: login.Password}).
		SetConnectTimeout(defaultConnectTimeout).
		SetServerSelectionTimeout(d.serverSelection).
		SetMaxPoolSize(1).
		SetAppName("pds-agent")
	if login.ReplicaSet != "" {
		opts.SetReplicaSet(login.ReplicaSet)
	}

	client, err := driver.Connect(opts)
	if err != nil {
		return nil, err
	}
	if err := client.Ping(ctx, nil); err != nil {
		_ = client.Disconnect(ctx)

		return nil, err
	}

	return &driverSession{client: client}, nil
}

type driverSession struct {
	client *driver.Client
}

func (s *driverSession) logicalTime(ctx context.Context) (bson.Timestamp, error) {
	reply, err := s.client.Database(adminDatabase).RunCommand(ctx, bson.D{{Key: "hello", Value: 1}}).Raw()
	if err != nil {
		return bson.Timestamp{}, err
	}

	return logicalTimeOf(reply)
}

func (s *driverSession) deleteHeartbeatsBefore(ctx context.Context, cutoff bson.Timestamp) (int64, error) {
	res, err := s.client.Database(adminDatabase).Collection(agentsCollection).DeleteMany(ctx, staleFilter(cutoff))
	if err != nil {
		return 0, err
	}

	return res.DeletedCount, nil
}

func (s *driverSession) close(ctx context.Context) error {
	return s.client.Disconnect(ctx)
}
