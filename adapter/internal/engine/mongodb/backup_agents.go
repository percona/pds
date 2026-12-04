package mongodb

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"sync"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/percona/pds/adapter/internal/client/kube"
	"github.com/percona/pds/adapter/internal/client/mongo"
	"github.com/percona/pds/adapter/internal/engine"
)

// StaleAgentAge is how far behind the cluster time a backup agent's heartbeat
// must be before its status is deleted. It is the backup tool's own rule: an
// agent rewrites its status every five seconds, and the tool allows for a
// thirty second connection timeout on top.
const StaleAgentAge = 35 * time.Second

const (
	firstRetry       = time.Minute
	lastRetry        = 15 * time.Minute
	defaultMongoPort = "27017"
)

// AgentStatusClearer deletes the stale backup agent statuses of one replica
// set.
type AgentStatusClearer interface {
	ClearStaleAgentStatuses(ctx context.Context, login mongo.Login, age time.Duration) (int, error)
}

var _ AgentStatusClearer = (*mongo.Client)(nil)

// BackupAgentSweeper unblocks a MongoDB database whose members went down while
// backups are on.
//
// A member's backup agent keeps a status in the database, and the agent of a
// member that is removed is stopped before it deletes it. Its last status, sent
// after the member left the replica set, carries an error. The operator reads
// every status, stale or not, and keeps the database initializing while one
// carries an error, and it refuses to start a backup until the database is
// ready. The backup tool deletes stale statuses only while a backup runs, so
// nothing ever does: the database stays Updating and takes no backup again.
//
// The sweeper deletes those stale statuses, by the backup tool's own rule, for
// a database whose members are all up and ready while the operator still says
// initializing. That state does not come from anything the sweeper can make
// worse: every agent that is still running rewrites its status within seconds.
type BackupAgentSweeper struct {
	objects Objects
	clearer AgentStatusClearer
	now     func() time.Time

	mu    sync.Mutex
	tries map[string]retry
}

type retry struct {
	next time.Time
	wait time.Duration
}

// SweepOption changes a BackupAgentSweeper.
type SweepOption func(*BackupAgentSweeper)

// WithSweepClock replaces the clock the backoff reads.
func WithSweepClock(now func() time.Time) SweepOption {
	return func(s *BackupAgentSweeper) { s.now = now }
}

// NewBackupAgentSweeper reads the operator's objects and clears statuses
// through clearer.
func NewBackupAgentSweeper(objects Objects, clearer AgentStatusClearer, opts ...SweepOption) *BackupAgentSweeper {
	s := &BackupAgentSweeper{objects: objects, clearer: clearer, now: time.Now, tries: map[string]retry{}}
	for _, opt := range opts {
		opt(s)
	}

	return s
}

// Sweep clears the stale backup agent statuses of every listed MongoDB
// database that is stuck, and returns how many it deleted for each. A
// database it tried is not tried again for a minute, and the wait doubles up
// to fifteen minutes while it stays stuck. Failures are joined in the error
// and never carry a password.
func (s *BackupAgentSweeper) Sweep(ctx context.Context, items []engine.Instance) (map[string]int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	cleared := map[string]int{}
	seen := map[string]bool{}
	var failures []error
	for _, item := range items {
		if item.Engine != EngineID || !changing(item.Status.Phase) {
			continue
		}
		key := item.Namespace + "/" + item.Name
		obj, err := s.objects.GetObject(ctx, serverResource, item.Namespace, item.Name)
		if errors.Is(err, kube.ErrObjectNotFound) {
			continue
		}
		if err != nil {
			failures = append(failures, fmt.Errorf("read the operator's object for %s: %w", item.Name, err))

			continue
		}
		set, waiting := waitsOnBackupAgents(obj)
		if !waiting {
			continue
		}
		seen[key] = true

		now := s.now()
		if t, ok := s.tries[key]; ok && now.Before(t.next) {
			continue
		}
		s.tries[key] = s.nextTry(key, now)

		login, err := loginOf(item, set)
		if err != nil {
			failures = append(failures, fmt.Errorf("clear the stale backup agent statuses of %s: %w", item.Name, err))

			continue
		}
		deleted, err := s.clearer.ClearStaleAgentStatuses(ctx, login, StaleAgentAge)
		if err != nil {
			failures = append(failures, fmt.Errorf("clear the stale backup agent statuses of %s: %w", item.Name, err))

			continue
		}
		if deleted > 0 {
			cleared[item.Name] = deleted
		}
	}

	// A database that is no longer stuck starts over, so the next time its
	// members go down it is tried at once.
	for key := range s.tries {
		if !seen[key] {
			delete(s.tries, key)
		}
	}

	return cleared, errors.Join(failures...)
}

func (s *BackupAgentSweeper) nextTry(key string, now time.Time) retry {
	wait := firstRetry
	if t, ok := s.tries[key]; ok {
		wait = min(t.wait*2, lastRetry)
	}

	return retry{next: now.Add(wait), wait: wait}
}

// changing is a phase a stuck database reads as. The provider reports every
// change as Provisioning, and only an agent that saw the database Ready turns
// that into Updating, so after an agent restart a stuck database reads
// Provisioning. A database that is being restored, deleted or has failed is
// left alone.
func changing(phase string) bool {
	return phase == engine.PhaseUpdating || phase == engine.PhaseProvisioning
}

type replicaSet struct {
	name string
	size int
}

// waitsOnBackupAgents says the operator holds the database initializing while
// its replica set is the size asked for and every member is ready, and returns
// that replica set's name and size. Members that are still starting, stopping
// or restarting keep the sweeper away.
func waitsOnBackupAgents(obj *unstructured.Unstructured) (replicaSet, bool) {
	state, _, _ := unstructured.NestedString(obj.Object, "status", "state")
	if state != "initializing" {
		return replicaSet{}, false
	}
	sets, found, err := unstructured.NestedSlice(obj.Object, "spec", "replsets")
	if err != nil || !found || len(sets) == 0 {
		return replicaSet{}, false
	}
	set, ok := sets[0].(map[string]any)
	if !ok {
		return replicaSet{}, false
	}
	name, _, _ := unstructured.NestedString(set, "name")
	want, found, err := unstructured.NestedInt64(set, "size")
	if name == "" || err != nil || !found || want < 1 {
		return replicaSet{}, false
	}
	status, _, _ := unstructured.NestedString(obj.Object, "status", "replsets", name, "status")
	size, _, _ := unstructured.NestedInt64(obj.Object, "status", "replsets", name, "size")
	ready, _, _ := unstructured.NestedInt64(obj.Object, "status", "replsets", name, "ready")
	if status != "ready" || size != want || ready != want {
		return replicaSet{}, false
	}

	return replicaSet{name: name, size: int(want)}, true
}

// loginOf is the database administrator's login the provider published,
// which the listed database already carries. When the published connection
// points at external load balancers (no replicaSet query parameter), the
// in-cluster agent dials the replica set's pod addresses directly so a
// load balancer allow list never blocks it.
func loginOf(item engine.Instance, set replicaSet) (mongo.Login, error) {
	if item.Connection == nil || len(item.Connection.Members) == 0 || item.Connection.URI == "" {
		return mongo.Login{}, errors.New("the database has no published connection yet")
	}
	parsed, err := url.Parse(item.Connection.URI)
	if err != nil || parsed.User == nil {
		return mongo.Login{}, errors.New("the published connection cannot be read")
	}
	password, ok := parsed.User.Password()
	if !ok || password == "" {
		return mongo.Login{}, errors.New("the published connection carries no password")
	}

	members := item.Connection.Members
	rs := parsed.Query().Get("replicaSet")
	if rs == "" {
		rs = set.name
		members = inClusterMembers(item, set)
	}

	return mongo.Login{
		Members:    members,
		Username:   parsed.User.Username(),
		Password:   password,
		ReplicaSet: rs,
	}, nil
}

func inClusterMembers(item engine.Instance, set replicaSet) []string {
	port := defaultMongoPort
	switch {
	case item.Connection.Port > 0:
		port = strconv.Itoa(item.Connection.Port)
	case len(item.Connection.Members) > 0:
		if _, p, err := net.SplitHostPort(item.Connection.Members[0]); err == nil && p != "" {
			port = p
		}
	}

	members := make([]string, 0, set.size)
	for i := range set.size {
		host := fmt.Sprintf("%s-%s-%d.%s-%s.%s.svc.cluster.local", item.Name, set.name, i, item.Name, set.name, item.Namespace)
		members = append(members, net.JoinHostPort(host, port))
	}

	return members
}
