package managed_test

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/smithy-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/percona/pds/adapter/internal/client/aws"
	"github.com/percona/pds/adapter/internal/hub"
	"github.com/percona/pds/adapter/internal/managed"
	"github.com/percona/pds/adapter/internal/provision"
	"github.com/percona/pds/adapter/internal/store"
	"github.com/percona/pds/adapter/internal/testutil"
)

var counter atomic.Int64

type fakeCloud struct {
	mu        sync.Mutex
	calls     []string
	targets   []aws.Target
	specs     []aws.StackSpec
	cidrs     [][]string
	failAt    map[string][]error
	stacks    []aws.StackState
	closeNote string
	preflight *aws.Refusal
	needs     aws.Needs
	// vcpuQuota, when set, makes the preflight refuse a create that needs more
	// vCPUs than it, the way the account's On-Demand quota does. spotVCPUQuota
	// does the same for a Spot create and the Spot quota.
	vcpuQuota     int
	spotVCPUQuota int
	buckets       []string
	tags          []map[string]string

	// What the update, drift and cluster reads answer, and what they were asked.
	plans      []aws.ChangePlan
	updates    []aws.UpdateSpec
	applied    []string
	discarded  []string
	drifts     []aws.Drift
	clusters   []aws.KubernetesState
	stackState *aws.StackState
}

func (f *fakeCloud) record(name string, t aws.Target) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, name)
	f.targets = append(f.targets, t)
	if q := f.failAt[name]; len(q) > 0 {
		err := q[0]
		f.failAt[name] = q[1:]

		return err
	}

	return nil
}

func (f *fakeCloud) count(name string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if c == name {
			n++
		}
	}

	return n
}

func (f *fakeCloud) CheckRole(_ context.Context, t aws.Target) error {
	return f.record("check-role", t)
}

func (f *fakeCloud) Preflight(_ context.Context, t aws.Target, needs aws.Needs) (aws.Refusal, bool) {
	_ = f.record("preflight", t)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.needs = needs
	if !needs.Spot && f.vcpuQuota > 0 && needs.VCPUs > f.vcpuQuota {
		return aws.Refusal{Reason: aws.ReasonQuota, Service: "Amazon EC2", Item: "running On-Demand Standard instance vCPUs", Region: t.Region}, true
	}
	if needs.Spot && f.spotVCPUQuota > 0 && needs.VCPUs > f.spotVCPUQuota {
		return aws.Refusal{Reason: aws.ReasonQuota, Service: "Amazon EC2", Item: "All Standard (A, C, D, H, I, M, R, T, Z) Spot Instance Requests", Region: t.Region}, true
	}
	if f.preflight == nil {
		return aws.Refusal{}, false
	}

	return *f.preflight, true
}

func (f *fakeCloud) EnsureBucket(_ context.Context, t aws.Target, bucket string, tags map[string]string) error {
	f.mu.Lock()
	f.buckets = append(f.buckets, bucket)
	f.tags = append(f.tags, tags)
	f.mu.Unlock()

	return f.record("ensure-bucket", t)
}

func (f *fakeCloud) EnsureStack(_ context.Context, t aws.Target, spec aws.StackSpec) error {
	f.mu.Lock()
	f.specs = append(f.specs, spec)
	f.mu.Unlock()

	return f.record("ensure-stack", t)
}

func (f *fakeCloud) DeleteStack(_ context.Context, t aws.Target) error {
	return f.record("delete-stack", t)
}

func (f *fakeCloud) Stack(_ context.Context, t aws.Target) (aws.StackState, error) {
	if err := f.record("stack", t); err != nil {
		return aws.StackState{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.stacks) == 0 {
		if f.stackState != nil {
			return *f.stackState, nil
		}

		return aws.StackState{Exists: true, Status: "CREATE_COMPLETE"}, nil
	}
	state := f.stacks[0]
	if len(f.stacks) > 1 {
		f.stacks = f.stacks[1:]
	}

	return state, nil
}

func (f *fakeCloud) OpenAccess(_ context.Context, t aws.Target, cidrs []string) (aws.ClusterAccess, error) {
	f.mu.Lock()
	f.cidrs = append(f.cidrs, cidrs)
	f.mu.Unlock()

	return aws.ClusterAccess{Endpoint: "https://eks.example", CA: []byte("ca")}, f.record("open-access", t)
}

func (f *fakeCloud) CloseAccess(_ context.Context, t aws.Target) (string, error) {
	note := f.closeNote
	if note == "" {
		note = "Closed the public endpoint."
	}

	return note, f.record("close-access", t)
}

func (f *fakeCloud) KubeToken(_ context.Context, t aws.Target) (string, error) {
	return "k8s-aws-v1.token", f.record("kube-token", t)
}

type fakeKube struct {
	mu      sync.Mutex
	fluxErr error
	fluxes  []string
	joins   []managed.Join
	access  []managed.KubeAccess
}

func (f *fakeKube) InstallFlux(_ context.Context, access managed.KubeAccess, version string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fluxErr != nil {
		return f.fluxErr
	}
	f.fluxes = append(f.fluxes, version)
	f.access = append(f.access, access)

	return nil
}

func (f *fakeKube) WriteJoin(_ context.Context, access managed.KubeAccess, join managed.Join) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.joins = append(f.joins, join)
	f.access = append(f.access, access)

	return nil
}

type fakeHub struct {
	mu        sync.Mutex
	writeErr  error
	written   map[string][]byte
	joins     int
	connected atomic.Bool
	release   *hub.HeartbeatRelease
}

func (f *fakeHub) Join(_ context.Context, _ uint, environment string) (managed.Join, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.joins++

	return managed.Join{Environment: environment, AgentToken: "agt_secret", GitURL: "ssh://git@github.com/o/r.git", Namespace: "pds"}, nil
}

func (f *fakeHub) WriteRelease(_ context.Context, _ uint, _ string, files map[string][]byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.writeErr != nil {
		return f.writeErr
	}
	f.written = files

	return nil
}

func (f *fakeHub) Connected(context.Context, uint, string) (bool, error) {
	return f.connected.Load(), nil
}

func (f *fakeHub) Release(context.Context, uint, string) (hub.HeartbeatRelease, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.release == nil {
		return hub.HeartbeatRelease{}, false, nil
	}

	return *f.release, true, nil
}

type lab struct {
	t      *testing.T
	db     *store.Store
	prov   *store.Provisioning
	cloud  *fakeCloud
	kube   *fakeKube
	hub    *fakeHub
	team   uint
	env    string
	connID string
	envID  string
	deps   managed.Deps
	kind   string
}

func newLab(t *testing.T) *lab { return newSizedLab(t, "", 0) }

// newSizedLab is a lab whose environment was created with the given node group.
// An empty type and a zero count leave each to the default.
func newSizedLab(t *testing.T, nodeType string, nodeCount int) *lab {
	t.Helper()

	return newCapacityLab(t, nodeType, nodeCount, "")
}

// newCapacityLab is newSizedLab with a capacity type, which is empty for the
// default.
func newCapacityLab(t *testing.T, nodeType string, nodeCount int, capacityType string) *lab {
	t.Helper()

	db := testutil.LiveStore(t, "set ADAPTER_TEST_DATABASE_URL to run managed environment steps against a live PostgreSQL")

	n := counter.Add(1)
	now := time.Now().UTC()
	org := store.Organization{Name: fmt.Sprintf("managed-%d-%d", now.UnixNano(), n), CreatedAt: now}
	require.NoError(t, db.Gorm().WithContext(t.Context()).Create(&org).Error)
	team := store.Team{OrganizationID: org.ID, Name: "default", CreatedAt: now}
	require.NoError(t, db.Gorm().WithContext(t.Context()).Create(&team).Error)

	connID := fmt.Sprintf("%012x", (now.UnixNano()/1000+n)%(1<<48))
	envID := fmt.Sprintf("%012x", (now.UnixNano()/1000+n+1<<40)%(1<<48))
	conn := store.CloudConnection{
		ID: connID, TeamID: team.ID, AccountID: "111122223333", Alias: "acme", ExternalID: "external",
		StackName: "pds-aaaaaaaaaaaa", StackRegion: "eu-west-1", AllowedRegions: []string{"eu-west-1"},
		State: store.CloudReady, CreatedAt: now, UpdatedAt: now,
	}
	require.NoError(t, db.Gorm().WithContext(t.Context()).Create(&conn).Error)
	_, err := db.ManagedEnvironments().Create(t.Context(), store.NewManagedEnvironment{
		ID: envID, TeamID: team.ID, Name: "orders", ConnectionID: conn.ID, Region: "eu-west-1",
		NodeType: nodeType, NodeCount: nodeCount, CapacityType: capacityType,
	}, now)
	require.NoError(t, err)

	l := &lab{
		t: t, db: db, prov: db.Provisioning(), team: team.ID, env: "orders", connID: connID, envID: envID,
		cloud: &fakeCloud{failAt: map[string][]error{}}, kube: &fakeKube{}, hub: &fakeHub{},
		kind: fmt.Sprintf("create-%d-%d", now.UnixNano(), n),
	}
	l.deps = managed.Deps{
		Records: db.ManagedEnvironments(), Connections: db.CloudConnections(),
		Cloud: l.cloud, Cluster: l.kube, Hub: l.hub,
		Settings: managed.Settings{
			OutgoingCIDRs: []string{"203.0.113.7/32"}, FluxVersion: "2.5.1", ChartVersion: "0.1.0", ChartURL: "oci://ghcr.io/percona/charts",
			HubURL: "https://hub.example", ImageRepository: "ghcr.io/percona/pds-adapter", ImageTag: "0.1.0",
			PollEvery: time.Millisecond, StackWait: time.Second, JoinWait: 50 * time.Millisecond,
			ReleaseWait: 50 * time.Millisecond,
		},
	}

	return l
}

// engine builds an engine that runs only this lab's create kind, so a run another
// test left behind is never claimed.
func (l *lab) engine() *provision.Engine {
	l.t.Helper()

	kind := managed.CreateKind(l.deps)
	kind.Name = l.kind
	e, err := provision.New(l.prov, []provision.Kind{kind}, provision.Options{
		Owner: "worker-1", LeaseTTL: time.Minute, RenewEvery: 10 * time.Millisecond,
		MaxAttempts: 3, Backoff: func(int) time.Duration { return time.Minute },
	})
	require.NoError(l.t, err)

	return e
}

func (l *lab) start(e *provision.Engine) store.ProvisioningRun {
	l.t.Helper()

	run, err := e.Start(l.t.Context(), l.team, l.env, l.kind)
	require.NoError(l.t, err)

	return run
}

func (l *lab) run(id uint) store.ProvisioningRun {
	l.t.Helper()

	r, err := l.prov.Run(l.t.Context(), id)
	require.NoError(l.t, err)

	return r
}

func (l *lab) steps(id uint) map[string]store.ProvisioningStep {
	l.t.Helper()

	rows, err := l.prov.Steps(l.t.Context(), id)
	require.NoError(l.t, err)
	out := map[string]store.ProvisioningStep{}
	for _, r := range rows {
		out[r.Name] = r
	}

	return out
}

func apiErr(code, message string) error { return &smithy.GenericAPIError{Code: code, Message: message} }

func TestCreateBuildsTheEnvironmentAndMakesItReady(t *testing.T) {
	l := newLab(t)
	l.hub.connected.Store(true)
	e := l.engine()
	run := l.start(e)

	ran, err := e.RunOnce(t.Context())
	require.NoError(t, err)
	require.True(t, ran)

	got := l.run(run.ID)
	require.Equal(t, store.RunSucceeded, got.Status, got.Message)

	spec := l.cloud.specs[0]
	assert.Equal(t, managed.NetworkTemplate, spec.Template)
	assert.Equal(t, l.envID, spec.Parameters["EnvironmentId"])
	assert.Equal(t, "pds-"+l.envID, spec.Parameters["EksName"])
	assert.Equal(t, "arn:aws:iam::111122223333:role/pds/"+l.connID+"/pds-"+l.connID+"-eks-cluster", spec.Parameters["EksRoleArn"])
	assert.Equal(t, "arn:aws:iam::111122223333:role/pds/"+l.connID+"/pds-"+l.connID+"-agent", spec.Parameters["AgentRoleArn"],
		"the agent runs as the connection's agent role, which is how it reaches IAM")
	assert.Equal(t, "arn:aws:iam::111122223333:role/pds/"+l.connID+"/pds-"+l.connID+"-cloudformation", spec.ServiceRoleARN)
	assert.Equal(t, l.envID, spec.Tags["percona.com/pds"])
	assert.Equal(t, strconv.Itoa(managed.TemplateRevision), spec.Tags["percona.com/pds-template-revision"])

	target := l.cloud.targets[0]
	assert.Equal(t, "arn:aws:iam::111122223333:role/pds/"+l.connID+"/pds-"+l.connID+"-control-plane", target.RoleARN)
	assert.Equal(t, "external", target.ExternalID)
	assert.Equal(t, "pds-env-"+l.envID, target.StackName)
	assert.True(t, strings.HasPrefix(target.SourceIdentity, "pds-job-"))

	assert.Equal(t, []string{"2.5.1"}, l.kube.fluxes)
	assert.Equal(t, "https://eks.example", l.kube.access[0].Endpoint)
	assert.Equal(t, "k8s-aws-v1.token", l.kube.access[0].Token)
	require.Len(t, l.kube.joins, 1)
	assert.Equal(t, "agt_secret", l.kube.joins[0].AgentToken)

	release := string(l.hub.written["clusters/orders/platform/pds/helmrelease.yaml"])
	assert.Contains(t, release, "version: 0.1.0")
	assert.NotContains(t, release, "agt_secret", "the token never reaches Git")
	assert.Contains(t, string(l.hub.written["clusters/orders/platform/pds/helmrepository.yaml"]), "type: oci")
	assert.Contains(t, string(l.hub.written["clusters/orders/platform/pds/kustomization.yaml"]), "helmrelease.yaml")

	for _, cidrs := range l.cloud.cidrs {
		assert.Equal(t, []string{"203.0.113.7/32"}, cidrs)
	}
	assert.GreaterOrEqual(t, l.cloud.count("open-access"), 3, "each step that needs the cluster reopens the window")
	assert.Equal(t, 1, l.cloud.count("close-access"))
	assert.Nil(t, got.WindowOpenedAt, "the window is recorded closed")
}

func TestARevokedRoleParksTheRunInsteadOfFailingIt(t *testing.T) {
	l := newLab(t)
	l.cloud.failAt["check-role"] = []error{fmt.Errorf("%w: denied", aws.ErrAssumeDenied)}
	e := l.engine()
	run := l.start(e)

	_, err := e.RunOnce(t.Context())
	require.NoError(t, err)

	got := l.run(run.ID)
	assert.Equal(t, store.RunPaused, got.Status)
	assert.Equal(t, provision.WaitingForConnection, got.Message)
}

func TestAQuotaRefusalFailsTheStepWithASentenceThatNamesTheAccount(t *testing.T) {
	l := newLab(t)
	l.cloud.failAt["ensure-stack"] = []error{apiErr("VpcLimitExceeded", "The maximum number of VPCs has been reached. arn:aws:sts::1:assumed-role/x")}
	e := l.engine()
	run := l.start(e)

	_, err := e.RunOnce(t.Context())
	require.NoError(t, err)

	got := l.run(run.ID)
	assert.Equal(t, store.RunFailed, got.Status)
	step := l.steps(run.ID)["create-stack"]
	assert.Equal(t, store.StepFailed, step.Status)
	assert.Contains(t, step.Failure, "111122223333")
	assert.Contains(t, step.Failure, "VPCs per Region")
	assert.Contains(t, step.Failure, "eu-west-1")
	assert.NotContains(t, step.Failure, "arn:")
	assert.Equal(t, step.Failure, got.Message)
}

func TestAPreflightRefusalFailsBeforeAnythingIsBuilt(t *testing.T) {
	l := newLab(t)
	l.cloud.preflight = &aws.Refusal{Reason: aws.ReasonQuota, Service: "Amazon EC2", Item: "Elastic IP addresses per Region", Region: "eu-west-1"}
	e := l.engine()
	run := l.start(e)

	_, err := e.RunOnce(t.Context())
	require.NoError(t, err)

	got := l.run(run.ID)
	assert.Equal(t, store.RunFailed, got.Status)
	step := l.steps(run.ID)["assume-role"]
	assert.Equal(t, store.StepFailed, step.Status)
	assert.Contains(t, step.Failure, "Elastic IP addresses per Region")
	assert.Contains(t, step.Failure, "111122223333")
	assert.Equal(t, 0, l.cloud.count("ensure-stack"), "nothing exists in AWS yet")
	assert.Equal(t, 12, l.cloud.needs.VCPUs, "three m6i.xlarge nodes")
}

func TestCreateBuildsTheStoredNodeGroup(t *testing.T) {
	l := newSizedLab(t, "m6i.large", 5)
	l.hub.connected.Store(true)
	e := l.engine()
	run := l.start(e)

	l.work(e)

	require.Equal(t, store.RunSucceeded, l.run(run.ID).Status, l.run(run.ID).Message)
	require.Len(t, l.cloud.specs, 1)
	assert.Equal(t, "m6i.large", l.cloud.specs[0].Parameters["NodeInstanceType"])
	assert.Equal(t, "5", l.cloud.specs[0].Parameters["NodeCount"])
	assert.Equal(t, 10, l.cloud.needs.VCPUs, "five nodes of two vCPUs")
}

func TestCreateWithNoStoredSizeBuildsTheTemplatesDefault(t *testing.T) {
	l := newLab(t)
	l.hub.connected.Store(true)
	e := l.engine()
	run := l.start(e)

	l.work(e)

	require.Equal(t, store.RunSucceeded, l.run(run.ID).Status, l.run(run.ID).Message)
	assert.Equal(t, "m6i.xlarge", l.cloud.specs[0].Parameters["NodeInstanceType"])
	assert.Equal(t, "3", l.cloud.specs[0].Parameters["NodeCount"])
	assert.Equal(t, 12, l.cloud.needs.VCPUs)
	assert.Equal(t, "ON_DEMAND", l.cloud.specs[0].Parameters["NodeCapacityType"], "a record that names no capacity builds what every environment did before")
	assert.False(t, l.cloud.needs.Spot)
}

func TestCreateBuildsSpotNodesForASpotEnvironment(t *testing.T) {
	l := newCapacityLab(t, "m6i.large", 3, "SPOT")
	l.hub.connected.Store(true)
	e := l.engine()
	run := l.start(e)

	l.work(e)

	require.Equal(t, store.RunSucceeded, l.run(run.ID).Status, l.run(run.ID).Message)
	require.Len(t, l.cloud.specs, 1)
	assert.Equal(t, "SPOT", l.cloud.specs[0].Parameters["NodeCapacityType"])
	assert.True(t, l.cloud.needs.Spot, "the quota check follows the capacity type")
	assert.Equal(t, 6, l.cloud.needs.VCPUs, "three nodes of two vCPUs")
}

func TestThePreflightRefusesASpotSizeTheSpotQuotaDoesNotCover(t *testing.T) {
	l := newCapacityLab(t, "m6i.large", 3, "SPOT")
	l.cloud.vcpuQuota = 256
	l.cloud.spotVCPUQuota = 5
	e := l.engine()
	run := l.start(e)

	l.work(e)

	require.Equal(t, store.RunFailed, l.run(run.ID).Status)
	step := l.steps(run.ID)["assume-role"]
	assert.Equal(t, store.StepFailed, step.Status)
	assert.Contains(t, step.Failure, "All Standard (A, C, D, H, I, M, R, T, Z) Spot Instance Requests", "the sentence names the quota that is short")
	assert.NotContains(t, step.Failure, "On-Demand")
	assert.Zero(t, l.cloud.count("ensure-stack"), "nothing is built for a size the account cannot hold")
}

func TestThePreflightPassesASpotSizeWhenOnlyTheOnDemandQuotaIsShort(t *testing.T) {
	l := newCapacityLab(t, "m6i.large", 3, "SPOT")
	l.cloud.vcpuQuota = 1
	l.cloud.spotVCPUQuota = 6
	l.hub.connected.Store(true)
	e := l.engine()
	run := l.start(e)

	l.work(e)

	assert.Equal(t, store.RunSucceeded, l.run(run.ID).Status, l.run(run.ID).Message)
}

func TestThePreflightIgnoresTheSpotQuotaForAnOnDemandEnvironment(t *testing.T) {
	l := newSizedLab(t, "m6i.large", 3)
	l.cloud.vcpuQuota = 6
	l.cloud.spotVCPUQuota = 1
	l.hub.connected.Store(true)
	e := l.engine()
	run := l.start(e)

	l.work(e)

	assert.Equal(t, store.RunSucceeded, l.run(run.ID).Status, l.run(run.ID).Message)
}

func TestThePreflightRefusesASizeTheVCPUQuotaDoesNotCover(t *testing.T) {
	l := newSizedLab(t, "m6i.2xlarge", 6)
	l.cloud.vcpuQuota = 32
	e := l.engine()
	run := l.start(e)

	l.work(e)

	require.Equal(t, store.RunFailed, l.run(run.ID).Status)
	step := l.steps(run.ID)["assume-role"]
	assert.Equal(t, store.StepFailed, step.Status)
	assert.Contains(t, step.Failure, "On-Demand Standard instance vCPUs")
	assert.Equal(t, 48, l.cloud.needs.VCPUs, "six nodes of eight vCPUs")
	assert.Zero(t, l.cloud.count("ensure-stack"), "nothing is built for a size the account cannot hold")
}

func TestThePreflightPassesASizeTheVCPUQuotaCovers(t *testing.T) {
	l := newSizedLab(t, "m6i.large", 3)
	l.cloud.vcpuQuota = 6
	l.hub.connected.Store(true)
	e := l.engine()
	run := l.start(e)

	l.work(e)

	assert.Equal(t, store.RunSucceeded, l.run(run.ID).Status, l.run(run.ID).Message)
}

func TestEveryNodeTypeAPersonMayChooseHasVCPUsForThePreflight(t *testing.T) {
	for _, nodeType := range managed.NodeTypes {
		vcpus, ok := managed.VCPUsPerNode(nodeType)
		assert.True(t, ok, nodeType)
		assert.Positive(t, vcpus, nodeType)
	}
	_, ok := managed.VCPUsPerNode("m7g.large")
	assert.False(t, ok, "a type PDS does not offer has no vCPU count")
}

func TestTheBackupBucketIsMadeInTheAccountAndTaggedWithTheEnvironment(t *testing.T) {
	l := newLab(t)
	l.hub.connected.Store(true)
	e := l.engine()
	run := l.start(e)

	_, err := e.RunOnce(t.Context())
	require.NoError(t, err)

	require.Equal(t, store.RunSucceeded, l.run(run.ID).Status)
	assert.Equal(t, []string{"pds-111122223333-" + l.envID}, l.cloud.buckets)
	assert.Equal(t, l.envID, l.cloud.tags[0]["percona.com/pds"])
	release := string(l.hub.written["clusters/orders/platform/pds/helmrelease.yaml"])
	assert.Contains(t, release, "bucket: pds-111122223333-"+l.envID)
	assert.Contains(t, release, "region: eu-west-1")
}

func TestABucketRefusalFailsTheStepWithATypedSentence(t *testing.T) {
	l := newLab(t)
	l.cloud.failAt["ensure-bucket"] = []error{apiErr("AccessDenied", "User: arn:aws:sts::1:assumed-role/x is not authorized to perform: s3:CreateBucket")}
	e := l.engine()
	run := l.start(e)

	_, err := e.RunOnce(t.Context())
	require.NoError(t, err)

	step := l.steps(run.ID)["create-bucket"]
	assert.Equal(t, store.StepFailed, step.Status)
	assert.Contains(t, step.Failure, "s3:CreateBucket")
	assert.NotContains(t, step.Failure, "arn:")
}

func TestThrottlingRetriesTheStepByItself(t *testing.T) {
	l := newLab(t)
	l.cloud.failAt["ensure-stack"] = []error{apiErr("Throttling", "Rate exceeded")}
	e := l.engine()
	run := l.start(e)

	_, err := e.RunOnce(t.Context())
	require.NoError(t, err)

	assert.Equal(t, store.RunQueued, l.run(run.ID).Status, "a throttled step is queued to retry, not failed")
	assert.Equal(t, store.StepPending, l.steps(run.ID)["create-stack"].Status)
}

func TestAnUnknownFailureGetsTheGenericSentence(t *testing.T) {
	l := newLab(t)
	l.cloud.failAt["ensure-stack"] = []error{apiErr("InternalFailure", "boom"), apiErr("InternalFailure", "boom"), apiErr("InternalFailure", "boom")}
	e := l.engine()
	run := l.start(e)

	for range 3 {
		_, err := e.RunOnce(t.Context())
		require.NoError(t, err)
		l.requeue(run.ID)
	}

	step := l.steps(run.ID)["create-stack"]
	assert.Equal(t, store.StepFailed, step.Status)
	assert.Contains(t, step.Failure, "Contact Percona support")
}

func TestAGitFailureIsNotBlamedOnAWS(t *testing.T) {
	l := newLab(t)
	l.hub.writeErr = errors.New("github create repo o/r: HTTP 500")
	step := l.failAt("write-release")

	assert.NotContains(t, step.Failure, "AWS")
	assert.Contains(t, step.Failure, "control plane")
}

func TestAKubernetesFailureIsNotBlamedOnAWS(t *testing.T) {
	l := newLab(t)
	l.kube.fluxErr = errors.New("the server could not find the requested resource")
	step := l.failAt("install-flux")

	assert.NotContains(t, step.Failure, "AWS")
	assert.Contains(t, step.Failure, "Kubernetes cluster")
}

// failAt runs a create until the named step has used every attempt.
func (l *lab) failAt(name string) store.ProvisioningStep {
	l.t.Helper()
	e := l.engine()
	run := l.start(e)
	for range 10 {
		if l.steps(run.ID)[name].Status == store.StepFailed {
			break
		}
		_, err := e.RunOnce(l.t.Context())
		require.NoError(l.t, err)
		l.requeue(run.ID)
	}
	step := l.steps(run.ID)[name]
	require.Equal(l.t, store.StepFailed, step.Status)

	return step
}

// requeue makes a backing-off run claimable again without waiting out its backoff.
func (l *lab) requeue(id uint) {
	l.t.Helper()

	require.NoError(l.t, l.db.Gorm().WithContext(l.t.Context()).Model(&store.ProvisioningRun{}).
		Where("id = ? AND status = ?", id, store.RunQueued).Update("not_before", time.Now().Add(-time.Second)).Error)
}

func TestAFailedStackIsReportedThenStartedAgainOnRetry(t *testing.T) {
	l := newLab(t)
	l.cloud.stacks = []aws.StackState{
		{Exists: true, Status: "CREATE_FAILED", FailureReason: "The maximum number of VPCs has been reached. (Service: AmazonEC2; Status Code: 400; Error Code: VpcLimitExceeded; Request ID: x)"},
		{Exists: true, Status: "CREATE_FAILED"},
		{Exists: false},
		{Exists: true, Status: "CREATE_COMPLETE"},
	}
	l.hub.connected.Store(true)
	e := l.engine()
	run := l.start(e)

	_, err := e.RunOnce(t.Context())
	require.NoError(t, err)
	step := l.steps(run.ID)["wait-stack"]
	require.Equal(t, store.StepFailed, step.Status)
	assert.Contains(t, step.Failure, "VPCs per Region")
	assert.Equal(t, 0, l.cloud.count("delete-stack"), "a failed create is not rolled back by itself")

	require.NoError(t, e.Retry(t.Context(), l.team, l.env))
	_, err = e.RunOnce(t.Context())
	require.NoError(t, err)

	assert.Equal(t, store.RunSucceeded, l.run(run.ID).Status)
	assert.Equal(t, 1, l.cloud.count("delete-stack"))
	assert.Equal(t, 2, l.cloud.count("ensure-stack"), "the stack is made again once the failed one is gone")
	assert.Equal(t, 1, l.cloud.count("check-role"), "a retry re-runs only the failed step")
}

func TestAnEnvironmentThatNeverReportsFailsInFinishingAndRetryOnlyWaits(t *testing.T) {
	l := newLab(t)
	e := l.engine()
	run := l.start(e)

	_, err := e.RunOnce(t.Context())
	require.NoError(t, err)
	steps := l.steps(run.ID)
	require.Equal(t, store.StepFailed, steps["wait-heartbeat"].Status)
	assert.Contains(t, steps["wait-heartbeat"].Failure, "has not reported")
	assert.Equal(t, store.StepSucceeded, steps["close-access"].Status, "the window is closed before the wait")

	l.hub.connected.Store(true)
	require.NoError(t, e.Retry(t.Context(), l.team, l.env))
	_, err = e.RunOnce(t.Context())
	require.NoError(t, err)

	assert.Equal(t, store.RunSucceeded, l.run(run.ID).Status)
	assert.Equal(t, 1, l.cloud.count("ensure-stack"))
	assert.Equal(t, 1, l.hub.joins)
}

func TestCloseWindowClosesWhatTheSweeperFinds(t *testing.T) {
	l := newLab(t)

	note, err := managed.CloseWindow(l.deps)(t.Context(), store.ProvisioningRun{TeamID: l.team, Environment: l.env})
	require.NoError(t, err)

	assert.Equal(t, "Closed the public endpoint.", note)
	assert.Equal(t, "pds-"+l.envID, l.cloud.targets[0].EKSName)
}

func TestConnectionReadyFollowsTheConnectionState(t *testing.T) {
	l := newLab(t)
	run := store.ProvisioningRun{TeamID: l.team, Environment: l.env}
	assert.True(t, managed.ConnectionReady(l.deps)(t.Context(), run))

	_, err := l.db.CloudConnections().SaveCheck(t.Context(), l.connID, store.CloudCheck{State: store.CloudUnreachable, Reason: "x"}, time.Now())
	require.NoError(t, err)
	assert.False(t, managed.ConnectionReady(l.deps)(t.Context(), run))
}

func TestPhasesGroupTheStepsInTheFourPhasesTheConsoleShows(t *testing.T) {
	got := map[string]bool{}
	for _, name := range managed.CreateStepNames {
		got[managed.Phase(name)] = true
	}
	assert.Equal(t, map[string]bool{
		"Creating network and Kubernetes cluster": true, "Connecting to the environment": true,
		"Installing PDS": true, "Finishing": true,
	}, got)
	assert.Empty(t, managed.Phase("nonsense"))
}

var _ = errors.New

func TestCreateRecordsTheChartVersionItInstalledAndWhenTheEnvironmentWasReady(t *testing.T) {
	l := newLab(t)
	l.hub.connected.Store(true)
	e := l.engine()
	l.start(e)

	_, err := e.RunOnce(t.Context())
	require.NoError(t, err)

	rec, err := l.db.ManagedEnvironments().Get(t.Context(), l.team, l.env)
	require.NoError(t, err)
	assert.Equal(t, "0.1.0", rec.ChartVersion)
	assert.NotNil(t, rec.ReadyAt)
}
