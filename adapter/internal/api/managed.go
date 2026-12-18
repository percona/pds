package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/percona/pds/adapter/internal/auth"
	"github.com/percona/pds/adapter/internal/managed"
	"github.com/percona/pds/adapter/internal/service"
	"github.com/percona/pds/adapter/internal/store"
)

// Where an environment came from.
const (
	originConnected = "connected"
	originManaged   = "managed"
)

type refusalResponse struct {
	Reason  string `json:"reason"`
	Service string `json:"service,omitempty"`
	Item    string `json:"item,omitempty"`
	Region  string `json:"region,omitempty"`
}

type failureResponse struct {
	// Sentence is the safe sentence a person reads, with what to do next.
	Sentence string           `json:"sentence"`
	Action   string           `json:"action"`
	Refusal  *refusalResponse `json:"refusal,omitempty"`
}

type phaseResponse struct {
	Name   string `json:"name"`
	Status string `json:"status"`
}

type runResponse struct {
	ID         uint       `json:"id"`
	Kind       string     `json:"kind"`
	Status     string     `json:"status"`
	StartedAt  time.Time  `json:"startedAt"`
	FinishedAt *time.Time `json:"finishedAt,omitempty"`
}

// provisioningResponse is how the latest run of a managed environment stands.
type provisioningResponse struct {
	Run      runResponse      `json:"run"`
	Progress string           `json:"progress"`
	Message  string           `json:"message,omitempty"`
	Phases   []phaseResponse  `json:"phases"`
	Failure  *failureResponse `json:"failure,omitempty"`
}

type driftResponse struct {
	Resource string `json:"resource"`
	Detail   string `json:"detail"`
}

type maintenanceWindowResponse struct {
	// Day is 0 for Sunday to 6 for Saturday, Hour 0 to 23 in TimeZone.
	Day      int    `json:"day"`
	Hour     int    `json:"hour"`
	TimeZone string `json:"timeZone"`
	// NextStart and NextEnd are the window that is open now, or the next one.
	NextStart time.Time `json:"nextStart"`
	NextEnd   time.Time `json:"nextEnd"`
}

// lifecycleResponse is what the control plane knows about a managed
// environment's upgrades, drift and loss. It reads no AWS: the hourly check
// wrote what it found.
type lifecycleResponse struct {
	ChartVersion        string `json:"chartVersion,omitempty"`
	PendingChartVersion string `json:"pendingChartVersion,omitempty"`
	// SkippedChartVersion is the version that failed here and was rolled back.
	SkippedChartVersion string     `json:"skippedChartVersion,omitempty"`
	Deferred            bool       `json:"deferred"`
	DeferredUntil       *time.Time `json:"deferredUntil,omitempty"`

	MaintenanceWindow maintenanceWindowResponse `json:"maintenanceWindow"`

	TemplateRevision       int    `json:"templateRevision"`
	LatestTemplateRevision int    `json:"latestTemplateRevision"`
	TemplateOutOfDate      bool   `json:"templateOutOfDate"`
	TemplateSummary        string `json:"templateSummary,omitempty"`

	KubernetesVersion          string `json:"kubernetesVersion,omitempty"`
	KubernetesUpgradeAvailable bool   `json:"kubernetesUpgradeAvailable"`

	Drift          []driftResponse `json:"drift"`
	DriftCheckedAt *time.Time      `json:"driftCheckedAt,omitempty"`

	Lost       bool       `json:"lost"`
	LostReason string     `json:"lostReason,omitempty"`
	LostAt     *time.Time `json:"lostAt,omitempty"`
}

func lifecycleView(s managed.Status) lifecycleResponse {
	out := lifecycleResponse{
		ChartVersion: s.ChartVersion, PendingChartVersion: s.NextChart, SkippedChartVersion: s.SkippedVersion,
		Deferred: s.Deferred, DeferredUntil: s.DeferredUntil,
		MaintenanceWindow: maintenanceWindowResponse{
			Day: int(s.Window.Day), Hour: s.Window.Hour, TimeZone: s.Window.Zone, NextStart: s.WindowStart.UTC(), NextEnd: s.WindowEnd.UTC(),
		},
		TemplateRevision: s.TemplateRevision, LatestTemplateRevision: s.LatestTemplateRevision, TemplateOutOfDate: s.TemplateOutOfDate(),
		KubernetesVersion: s.KubernetesVersion, KubernetesUpgradeAvailable: s.KubernetesUpgradeAvailable,
		Drift: make([]driftResponse, 0, len(s.Drift)), DriftCheckedAt: s.DriftCheckedAt,
		Lost: s.Lost, LostAt: s.LostAt,
	}
	if out.TemplateOutOfDate {
		out.TemplateSummary = "Template revision " + strconv.Itoa(s.TemplateRevision) + ", latest " + strconv.Itoa(s.LatestTemplateRevision)
	}
	for _, item := range s.Drift {
		out.Drift = append(out.Drift, driftResponse{Resource: item.Resource, Detail: item.Detail})
	}
	if s.Lost {
		out.LostReason = managed.LostReason
	}

	return out
}

type runStartedResponse struct {
	Run          runResponse          `json:"run"`
	Provisioning provisioningResponse `json:"provisioning"`
}

type managedCreateRequest struct {
	Name   string `json:"name" validate:"required"`
	Region string `json:"region" validate:"required"`
	// NodeType, NodeCount and CapacityType are the node group. Leaving any out
	// keeps the default for it, so a client that knows no sizes builds
	// 3 x m6i.xlarge of On-Demand nodes.
	NodeType     string `json:"nodeType"`
	NodeCount    *int   `json:"nodeCount"`
	CapacityType string `json:"capacityType"`
}

type managedCreatedResponse struct {
	Environment environmentResponse `json:"environment"`
	Run         runResponse         `json:"run"`
}

type startRunRequest struct {
	Kind string `json:"kind" validate:"required,oneof=upgrade_pds upgrade_kubernetes rebuild"`
	// KubernetesVersion and ConfirmNodeGroupReplace only apply to
	// upgrade_kubernetes. With no version it updates the stack's template.
	KubernetesVersion       string `json:"kubernetesVersion"`
	ConfirmNodeGroupReplace bool   `json:"confirmNodeGroupReplace"`
}

type deferRequest struct {
	Days int `json:"days" validate:"required"`
}

type maintenanceWindowRequest struct {
	Day      *int   `json:"day" validate:"required"`
	Hour     *int   `json:"hour" validate:"required"`
	TimeZone string `json:"timeZone" validate:"required"`
}

type updatePreviewRequest struct {
	KubernetesVersion string `json:"kubernetesVersion"`
}

type changeResponse struct {
	Resource    string `json:"resource"`
	Type        string `json:"type"`
	Action      string `json:"action"`
	Replacement string `json:"replacement"`
}

// updatePreviewResponse is what an update of the stack would do. An update that
// replaces the network or the Kubernetes cluster is never started.
type updatePreviewResponse struct {
	ReplacesNetwork   bool             `json:"replacesNetwork"`
	ReplacesNodeGroup bool             `json:"replacesNodeGroup"`
	Changes           []changeResponse `json:"changes"`
}

type deleteEnvironmentRequest struct {
	Confirm string `json:"confirm"`
	// Scope is empty to delete everything, or pds_only to forget the
	// environment in PDS and leave what is in the AWS account.
	Scope string `json:"scope" validate:"omitempty,oneof=pds_only"`
}

func provisioningView(p managed.Provisioning) provisioningResponse {
	out := provisioningResponse{
		Run: runResponse{
			ID: p.Run.ID, Kind: p.Run.Kind, Status: p.Run.Status, StartedAt: p.Run.StartedAt.UTC(), FinishedAt: p.Run.FinishedAt,
		},
		Progress: p.Progress, Message: p.Message, Phases: make([]phaseResponse, 0, len(p.Phases)),
	}
	for _, phase := range p.Phases {
		out.Phases = append(out.Phases, phaseResponse{Name: phase.Name, Status: phase.Status})
	}
	if p.Failure != nil {
		out.Failure = &failureResponse{Sentence: p.Failure.Sentence, Action: p.Failure.Action}
		if r := p.Failure.Refusal; r != nil {
			out.Failure.Refusal = &refusalResponse{Reason: r.Reason, Service: r.Service, Item: r.Item, Region: r.Region}
		}
	}

	return out
}

func runView(run store.ProvisioningRun) runResponse {
	return runResponse{ID: run.ID, Kind: run.Kind, Status: run.Status, StartedAt: run.CreatedAt.UTC(), FinishedAt: run.FinishedAt}
}

// connectedState is the state of a connected environment: whether it reports.
func connectedState(connected bool) string {
	if connected {
		return managed.StateReady
	}

	return managed.StateDegraded
}

// withManaged adds what only a managed environment has to its row. row is the
// connected environment's row when the environment has reported in, and the
// zero value before then.
func withManaged(row environmentResponse, env managed.Managed, connected bool) environmentResponse {
	row.Name, row.Origin = env.Record.Name, originManaged
	row.ConnectionID, row.Region = env.Record.ConnectionID, env.Record.Region
	row.NodeType, row.NodeCount, row.CapacityType = env.Record.NodeType, env.Record.NodeCount, env.Record.CapacityType
	if row.Status == "" {
		row.Status = "pending"
	}
	row.State = managed.StateOf(env.Provisioning, connected, env.Record.LostAt != nil)
	if env.Lifecycle != nil {
		view := lifecycleView(*env.Lifecycle)
		row.Lifecycle = &view
	}
	if env.Provisioning.Run.ID != 0 {
		view := provisioningView(env.Provisioning)
		row.Provisioning = &view
	}

	return row
}

// handleGetEnvironment reads one environment of the Team the request acts in.
func (s *Server) handleGetEnvironment(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(chi.URLParam(r, "name"))
	rows, err := s.environmentRows(r.Context())
	if err != nil {
		Respond(w, r, nil, hubUnavailable(err))

		return
	}
	for _, row := range rows {
		if row.Name == name {
			Respond(w, r, row, nil)

			return
		}
	}

	Respond(w, r, nil, NotFound("That environment does not exist."))
}

// handleCreateManagedEnvironment records the environment and queues the run
// that builds it, then answers before anything exists in AWS.
func (s *Server) handleCreateManagedEnvironment(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.scopeOf(w, r)
	if !ok {
		return
	}
	if s.managedCreate == nil || s.managed == nil {
		Respond(w, r, nil, managedError(managed.ErrUnavailable))

		return
	}
	var req managedCreateRequest
	if err := s.decode(r, &req); err != nil {
		Respond(w, r, nil, err)

		return
	}
	created, err := s.managedCreate.Create(r.Context(), scope, managed.CreateInput{
		ConnectionID: chi.URLParam(r, "id"), Name: strings.TrimSpace(req.Name), Region: strings.TrimSpace(req.Region),
		NodeType: req.NodeType, NodeCount: req.NodeCount, CapacityType: req.CapacityType,
	})
	if err != nil {
		s.failManaged(w, r, managedEvent(service.ActionEnvironmentCreate, strings.TrimSpace(req.Name), ""), managedError(err))

		return
	}
	s.recordManaged(r, managedEvent(service.ActionEnvironmentCreate, created.Environment.Name, ""), nil)
	p, err := s.managed.Provisioning(r.Context(), scope.Team.ID, created.Environment.Name)
	if err != nil {
		Respond(w, r, nil, managedError(err))

		return
	}

	RespondWithStatus(w, r, http.StatusAccepted, managedCreatedResponse{
		Environment: withManaged(environmentResponse{}, managed.Managed{Record: created.Environment, Provisioning: p}, false),
		Run:         runView(created.Run),
	}, nil)
}

// handleStartRun queues an upgrade or a rebuild of a managed environment.
func (s *Server) handleStartRun(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.managerScope(w, r)
	if !ok {
		return
	}
	var req startRunRequest
	if err := s.decode(r, &req); err != nil {
		Respond(w, r, nil, err)

		return
	}
	name := strings.TrimSpace(chi.URLParam(r, "name"))
	run, err := s.managed.Start(r.Context(), scope, name, managed.StartRequest{
		Kind: req.Kind, KubernetesVersion: strings.TrimSpace(req.KubernetesVersion), ConfirmNodeGroupReplace: req.ConfirmNodeGroupReplace,
	})
	event := runEvent(name, req)
	if err != nil {
		s.failManaged(w, r, event, managedErrorFor(err, invalidRun))

		return
	}
	s.recordManaged(r, event, nil)

	s.respondRunStarted(w, r, scope, name, run)
}

// runEvent is the activity entry of a run a person starts.
func runEvent(name string, req startRunRequest) service.ActivityEvent {
	switch req.Kind {
	case managed.KindRebuild:
		return managedEvent(service.ActionEnvironmentRebuild, name, "")
	case managed.KindKubernetes:
		if v := strings.TrimSpace(req.KubernetesVersion); v != "" {
			return managedEvent(service.ActionEnvironmentUpgrade, name, "Upgrade Kubernetes to "+v)
		}

		return managedEvent(service.ActionEnvironmentUpgrade, name, "Update the environment's template")
	}

	return managedEvent(service.ActionEnvironmentUpgrade, name, "Upgrade PDS")
}

// managedEvent is the activity entry of a change to a managed environment. It
// starts as accepted, which is what a run that has only been queued is.
func managedEvent(action, environment, detail string) service.ActivityEvent {
	return service.ActivityEvent{
		Action: action, Environment: environment, Target: environment, Outcome: service.OutcomeAccepted, Detail: detail,
	}
}

// recordManaged writes the entry of a change. A refused change is recorded as
// failed with the sentence the person read, never the cause. A change to an
// environment the Team does not have is not recorded: nothing happened.
func (s *Server) recordManaged(r *http.Request, e service.ActivityEvent, refused error) {
	if refused != nil {
		var app *AppError
		if errors.As(refused, &app) && app.Code == CodeNotFound {
			return
		}
		e.Outcome, e.Error = service.OutcomeFailed, somethingWentWrong
		if app != nil {
			e.Error = app.Message
		}
	}
	s.activity.Record(r.Context(), e)
}

// failManaged records a refused change and answers it.
func (s *Server) failManaged(w http.ResponseWriter, r *http.Request, e service.ActivityEvent, refused error) {
	s.recordManaged(r, e, refused)
	Respond(w, r, nil, refused)
}

type remainsResponse struct {
	AccountID string `json:"accountId,omitempty"`
	Region    string `json:"region"`
	StackName string `json:"stackName"`
	EKSName   string `json:"eksName"`
	Bucket    string `json:"bucket,omitempty"`
}

// handleGetRemains names what Remove from PDS only leaves in the AWS account, for
// the dialog that asks the person to type the environment's name.
func (s *Server) handleGetRemains(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.managerScope(w, r)
	if !ok {
		return
	}
	got, err := s.managed.Remains(r.Context(), scope, strings.TrimSpace(chi.URLParam(r, "name")))
	if err != nil {
		Respond(w, r, nil, managedError(err))

		return
	}

	Respond(w, r, remainsResponse{
		AccountID: got.AccountID, Region: got.Region, StackName: got.StackName, EKSName: got.ClusterName, Bucket: got.Bucket,
	}, nil)
}

// handleDeferUpgrade puts the next chart version off.
func (s *Server) handleDeferUpgrade(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.managerScope(w, r)
	if !ok {
		return
	}
	var req deferRequest
	if err := s.decode(r, &req); err != nil {
		Respond(w, r, nil, err)

		return
	}
	name := strings.TrimSpace(chi.URLParam(r, "name"))
	days := strconv.Itoa(req.Days) + " days"
	if req.Days == 1 {
		days = "1 day"
	}
	event := managedEvent(service.ActionEnvironmentDefer, name, "Deferred for "+days)
	event.Outcome = service.OutcomeSucceeded
	if err := s.managed.Defer(r.Context(), scope, name, req.Days); err != nil {
		s.failManaged(w, r, event, managedErrorFor(err, invalidDeferral))

		return
	}
	s.recordManaged(r, event, nil)

	s.respondLifecycle(w, r, scope, name)
}

// handlePutMaintenanceWindow sets the weekly window the environment may be
// upgraded in.
func (s *Server) handlePutMaintenanceWindow(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.managerScope(w, r)
	if !ok {
		return
	}
	var req maintenanceWindowRequest
	if err := s.decode(r, &req); err != nil {
		Respond(w, r, nil, err)

		return
	}
	name := strings.TrimSpace(chi.URLParam(r, "name"))
	window := store.MaintenanceWindow{Day: time.Weekday(*req.Day), Hour: *req.Hour, Zone: strings.TrimSpace(req.TimeZone)}
	event := managedEvent(service.ActionEnvironmentWindow, name, fmt.Sprintf("%ss at %02d:00 %s", window.Day, window.Hour, window.Zone))
	event.Outcome = service.OutcomeSucceeded
	if err := s.managed.SetWindow(r.Context(), scope, name, window); err != nil {
		s.failManaged(w, r, event, managedErrorFor(err, invalidWindow))

		return
	}
	s.recordManaged(r, event, nil)

	s.respondLifecycle(w, r, scope, name)
}

// handlePreviewUpdate shows what an update of the stack would change. It makes a
// change set in the customer's account and removes it again.
func (s *Server) handlePreviewUpdate(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.managerScope(w, r)
	if !ok {
		return
	}
	var req updatePreviewRequest
	if err := decodeOptionalBody(r, &req); err != nil {
		Respond(w, r, nil, err)

		return
	}
	verdict, err := s.managed.PreviewUpdate(r.Context(), scope, strings.TrimSpace(chi.URLParam(r, "name")), managed.InfraUpdate{
		KubernetesVersion: strings.TrimSpace(req.KubernetesVersion),
	})
	if err != nil {
		Respond(w, r, nil, managedErrorFor(err, invalidRun))

		return
	}
	out := updatePreviewResponse{
		ReplacesNetwork: verdict.ReplacesNetwork, ReplacesNodeGroup: verdict.ReplacesNodeGroup,
		Changes: make([]changeResponse, 0, len(verdict.Plan.Changes)),
	}
	for _, c := range verdict.Plan.Changes {
		out.Changes = append(out.Changes, changeResponse{Resource: c.Resource, Type: c.Type, Action: c.Action, Replacement: c.Replacement})
	}

	Respond(w, r, out, nil)
}

// respondLifecycle answers a change to the lifecycle with where it stands now.
func (s *Server) respondLifecycle(w http.ResponseWriter, r *http.Request, scope auth.Scope, name string) {
	envs, err := s.managed.Environments(r.Context(), scope.Team.ID)
	if err != nil {
		Respond(w, r, nil, managedError(err))

		return
	}
	for _, env := range envs {
		if env.Record.Name == name && env.Lifecycle != nil {
			Respond(w, r, lifecycleView(*env.Lifecycle), nil)

			return
		}
	}

	Respond(w, r, nil, managedError(managed.ErrUnavailable))
}

// handleRetryRun re-runs the failed step of the environment's latest run.
func (s *Server) handleRetryRun(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.managerScope(w, r)
	if !ok {
		return
	}
	name := strings.TrimSpace(chi.URLParam(r, "name"))
	id, err := strconv.ParseUint(chi.URLParam(r, "runId"), 10, 64)
	if err != nil {
		Respond(w, r, nil, NotFound("That run does not exist."))

		return
	}
	event := managedEvent(service.ActionEnvironmentRetry, name, "")
	if err := s.managed.Retry(r.Context(), scope, name, uint(id)); err != nil {
		s.failManaged(w, r, event, managedError(err))

		return
	}
	s.recordManaged(r, event, nil)
	run, err := s.managedLatest(r, scope, name)
	if err != nil {
		Respond(w, r, nil, managedError(err))

		return
	}

	s.respondRunStarted(w, r, scope, name, run)
}

// deleteManagedEnvironment deletes a managed environment after its typed name,
// or forgets it in PDS only. It reports false for an environment that is not a
// managed one of the Team, which the caller then treats as a connected one.
func (s *Server) deleteManagedEnvironment(w http.ResponseWriter, r *http.Request, name string) bool {
	scope, ok := auth.ScopeFromContext(r.Context())
	if !ok || s.managed == nil || !s.managed.Has(r.Context(), scope.Team.ID, name) {
		return false
	}
	var req deleteEnvironmentRequest
	if err := decodeOptionalBody(r, &req); err != nil {
		Respond(w, r, nil, err)

		return true
	}
	if err := s.validate.Struct(&req); err != nil {
		Respond(w, r, nil, Validation("Scope can only be pds_only.").WithCause(err))

		return true
	}

	event := managedEvent(service.ActionEnvironmentDelete, name, "")
	if req.Scope == "pds_only" {
		event.Outcome, event.Detail = service.OutcomeSucceeded, "Removed from PDS only. Everything in AWS stays."
		if err := s.managed.RemoveFromPDS(r.Context(), scope, name, req.Confirm); err != nil {
			s.failManaged(w, r, event, managedError(err))

			return true
		}
		s.recordManaged(r, event, nil)
		RespondWithStatus(w, r, http.StatusNoContent, nil, nil)

		return true
	}
	run, err := s.managed.Delete(r.Context(), scope, name, req.Confirm)
	if err != nil {
		s.failManaged(w, r, event, managedError(err))

		return true
	}
	s.recordManaged(r, event, nil)
	s.respondRunStarted(w, r, scope, name, run)

	return true
}

func (s *Server) respondRunStarted(w http.ResponseWriter, r *http.Request, scope auth.Scope, name string, run store.ProvisioningRun) {
	p, err := s.managed.Provisioning(r.Context(), scope.Team.ID, name)
	if err != nil {
		Respond(w, r, nil, managedError(err))

		return
	}

	RespondWithStatus(w, r, http.StatusAccepted, runStartedResponse{Run: runView(run), Provisioning: provisioningView(p)}, nil)
}

func (s *Server) managedLatest(r *http.Request, scope auth.Scope, name string) (store.ProvisioningRun, error) {
	p, err := s.managed.Provisioning(r.Context(), scope.Team.ID, name)
	if err != nil {
		return store.ProvisioningRun{}, err
	}

	return store.ProvisioningRun{
		ID: p.Run.ID, Kind: p.Run.Kind, Status: p.Run.Status, CreatedAt: p.Run.StartedAt, FinishedAt: p.Run.FinishedAt,
	}, nil
}

// managerScope is the caller's scope, with 501 where this control plane cannot
// build managed environments.
func (s *Server) managerScope(w http.ResponseWriter, r *http.Request) (auth.Scope, bool) {
	scope, ok := s.scopeOf(w, r)
	if !ok {
		return auth.Scope{}, false
	}
	if s.managed == nil {
		Respond(w, r, nil, managedError(managed.ErrUnavailable))

		return auth.Scope{}, false
	}

	return scope, true
}

// decodeOptionalBody reads a JSON object when the request has a body, and
// leaves out untouched when it has none.
func decodeOptionalBody(r *http.Request, out any) error {
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxRequestBody))
	if err != nil {
		return Validation("That request body could not be read.").WithCause(err)
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return Validation("That request body is not valid JSON.").WithCause(err)
	}

	return nil
}

// What a request the managed routes cannot make sense of is told, by route.
const (
	invalidCreate   = "Check the environment name and the region, then try again."
	invalidRun      = "Check the run kind and the Kubernetes version, then try again."
	invalidDeferral = "Choose from 1 to 30 days."
	invalidWindow   = "Choose a day, an hour from 0 to 23 and a time zone such as Europe/Berlin."
)

func managedError(err error) error { return managedErrorFor(err, invalidCreate) }

// managedErrorFor maps what managed environments and their runs refuse onto the
// API's errors. Every sentence says what to do next, and none carries AWS text.
// invalid is the sentence for a request that makes no sense on this route.
func managedErrorFor(err error, invalid string) error {
	var notOffered *managed.NotOfferedError
	switch {
	case err == nil:
		return nil
	case errors.Is(err, store.ErrManagedEnvironmentUnknown):
		return NotFound("That managed environment does not exist.").WithCause(err)
	case errors.Is(err, store.ErrManagedEnvironmentExists):
		return Conflict("An environment with that name already exists in your team. Choose another name.").WithCause(err)
	case errors.Is(err, managed.ErrNodeType):
		return Validation(fmt.Sprintf("That node size is not available. Choose one of %s.", strings.Join(managed.NodeTypes, ", "))).WithCause(err)
	case errors.Is(err, managed.ErrNodeCount):
		return Validation(fmt.Sprintf("Choose a node count from %d to %d. Three nodes keep a database's members on different nodes.",
			managed.MinNodeCount, managed.MaxNodeCount)).WithCause(err)
	case errors.Is(err, managed.ErrCapacityType):
		return Validation(fmt.Sprintf("That capacity type is not available. Choose one of %s.", strings.Join(managed.CapacityTypes, ", "))).WithCause(err)
	case errors.As(err, &notOffered):
		return Validation(fmt.Sprintf("The node size %s is not offered in %s. Choose another node size, or another region.",
			notOffered.NodeType, notOffered.Region)).WithCause(err)
	case errors.Is(err, managed.ErrOfferingUnknown):
		return Downstream("PDS could not ask AWS whether that node size is offered in the region. Try again in a moment.", err)
	case errors.Is(err, managed.ErrInvalid):
		return Validation(invalid).WithCause(err)
	case errors.Is(err, managed.ErrUnavailable):
		return NotImplemented("This control plane cannot build or change managed environments. Contact Percona support.").WithCause(err)
	case errors.Is(err, managed.ErrConnectionNotReady):
		return Conflict("This AWS account is not ready. Open it, check the connection, then try again.").WithCause(err)
	case errors.Is(err, managed.ErrConfirm):
		return Validation("The name you typed is not the name of this environment. Type it exactly, then try again.").WithCause(err)
	case errors.Is(err, managed.ErrConnectionReachable):
		return Conflict("PDS can still reach this AWS account and the environment's Kubernetes cluster. Delete the environment instead of removing it from PDS only.").WithCause(err)
	case errors.Is(err, store.ErrRunActive):
		return Conflict("This environment already has a run in progress. Wait for it to finish, or retry it if it failed.").WithCause(err)
	case errors.Is(err, store.ErrNoFailedRun):
		return Conflict("This environment has no failed run to retry.").WithCause(err)
	case errors.Is(err, store.ErrRunNotFound):
		return NotFound("That run does not exist.").WithCause(err)
	case errors.Is(err, store.ErrCloudConnectionUnknown):
		return cloudError(err)
	case errors.Is(err, managed.ErrNothingToUpgrade):
		return Conflict("This environment is up to date, so there is nothing to upgrade.").WithCause(err)
	case errors.Is(err, managed.ErrAlreadyDeferred):
		return Conflict("This version was already deferred once. It upgrades in the next maintenance window, or upgrade it now.").WithCause(err)
	case errors.Is(err, managed.ErrNotReady):
		return Conflict("This environment has not finished connecting. Wait for its first run to finish, then try again.").WithCause(err)
	case errors.Is(err, managed.ErrLost):
		return Conflict("This environment's infrastructure is missing. Rebuild it to bring it back.").WithCause(err)
	case errors.Is(err, managed.ErrNotLost):
		return Conflict("Only an environment whose infrastructure is missing can be rebuilt. Check its state, then try again.").WithCause(err)
	case errors.Is(err, managed.ErrWouldReplace):
		return Conflict("This update would replace the network or the Kubernetes cluster, so PDS will not run it. Contact Percona support.").WithCause(err)
	case errors.Is(err, managed.ErrConfirmRequired):
		return Conflict("This update replaces the node group and restarts every database. Confirm it to go on.").WithCause(err)
	case errors.Is(err, store.ErrNotConnected):
		return Downstream("The control plane is not available. Try again in a moment.", err)
	}

	return Internal(somethingWentWrong, err)
}
