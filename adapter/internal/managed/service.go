package managed

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/percona/pds/adapter/internal/auth"
	"github.com/percona/pds/adapter/internal/client/aws"
	"github.com/percona/pds/adapter/internal/hub"
	"github.com/percona/pds/adapter/internal/service"
	"github.com/percona/pds/adapter/internal/store"
)

// What Create refuses beyond the stores' own errors.
var (
	// ErrUnavailable means this control plane cannot build managed
	// environments: it declares no outgoing addresses, or has no published
	// chart to install.
	ErrUnavailable = errors.New("managed environments are not available on this control plane")
	// ErrInvalid means the request cannot be a managed environment as it is.
	ErrInvalid = errors.New("invalid managed environment request")
	// ErrConnectionNotReady means the cloud connection did not pass its check.
	ErrConnectionNotReady = errors.New("the cloud connection is not ready")
)

// CreateInput names the managed environment a person asks for.
type CreateInput struct {
	ConnectionID string
	Name         string
	Region       string
	// NodeType, NodeCount and CapacityType are the node group. Empty and nil
	// leave each to the template's default, which is what a client that knows
	// no sizes gets: On-Demand nodes.
	NodeType     string
	NodeCount    *int
	CapacityType string
}

// Created is a managed environment that is now creating, and its run.
type Created struct {
	Environment store.ManagedEnvironment
	Run         store.ProvisioningRun
}

// NewRecords is the store a Creator records environments in.
type NewRecords interface {
	Create(ctx context.Context, in store.NewManagedEnvironment, now time.Time) (store.ManagedEnvironment, error)
	Remove(ctx context.Context, team uint, name string) error
}

// Verifier runs the connection check. *service.CloudConnections is the
// implementation.
type Verifier interface {
	Verify(ctx context.Context, scope auth.Scope, id string) (store.CloudConnection, error)
}

// Offerings asks AWS which node types a region offers. *aws.Infra is the
// implementation.
type Offerings interface {
	NodeTypeOffered(ctx context.Context, t aws.Target, nodeType string) (bool, error)
}

// Runs starts provisioning runs. *provision.Engine is the implementation.
type Runs interface {
	Start(ctx context.Context, team uint, environment, kind string) (store.ProvisioningRun, error)
}

// CreatorSettings are the facts about this deployment a create depends on.
type CreatorSettings struct {
	OutgoingCIDRs   []string
	ChartVersion    string
	ImageRepository string
}

// Creator accepts the request to create a managed environment: it refuses
// what cannot work before anything exists in AWS, then records the environment
// and queues its run.
type Creator struct {
	records   NewRecords
	verifier  Verifier
	offerings Offerings
	runs      Runs
	settings  CreatorSettings
	now       func() time.Time
}

// NewCreator builds a Creator.
func NewCreator(records NewRecords, verifier Verifier, offerings Offerings, runs Runs, settings CreatorSettings) *Creator {
	return &Creator{records: records, verifier: verifier, offerings: offerings, runs: runs, settings: settings, now: time.Now}
}

// Create checks the connection, records the environment and starts its create
// run. It returns before anything is built.
func (c *Creator) Create(ctx context.Context, scope auth.Scope, in CreateInput) (Created, error) {
	if len(c.settings.OutgoingCIDRs) == 0 || c.settings.ChartVersion == "" || c.settings.ImageRepository == "" {
		return Created{}, ErrUnavailable
	}
	if !hub.ValidEnvironmentName(in.Name) {
		return Created{}, fmt.Errorf("%w: %q is not an environment name", ErrInvalid, in.Name)
	}

	want, err := sizeOf(in)
	if err != nil {
		return Created{}, err
	}

	conn, err := c.verifier.Verify(ctx, scope, in.ConnectionID)
	if err != nil {
		return Created{}, err
	}
	if conn.State != store.CloudReady {
		return Created{}, ErrConnectionNotReady
	}
	if !service.AllowsRegion(conn.AllowedRegions, in.Region) {
		return Created{}, fmt.Errorf("%w: the connection does not allow the region %q", ErrInvalid, in.Region)
	}

	if want.typeNamed {
		if err := c.checkOffered(ctx, scope, conn, in.Region, want.nodeType); err != nil {
			return Created{}, err
		}
	}

	raw := make([]byte, 6)
	if _, err := rand.Read(raw); err != nil {
		return Created{}, fmt.Errorf("generate environment id: %w", err)
	}
	row, err := c.records.Create(ctx, store.NewManagedEnvironment{
		ID: hex.EncodeToString(raw), TeamID: scope.Team.ID, Name: in.Name, ConnectionID: conn.ID, Region: in.Region,
		NodeType: want.nodeType, NodeCount: want.count, CapacityType: want.capacityType,
	}, c.now())
	if err != nil {
		return Created{}, err
	}
	run, err := c.runs.Start(ctx, scope.Team.ID, in.Name, KindCreate)
	if err != nil {
		// A name must not stay held by an environment that was never started.
		return Created{}, errors.Join(err, c.records.Remove(ctx, scope.Team.ID, in.Name))
	}

	return Created{Environment: row, Run: run}, nil
}

// checkOffered asks AWS, as the connection's role, whether the region offers
// the node type, so a type it does not is refused before anything is recorded
// or built.
func (c *Creator) checkOffered(ctx context.Context, scope auth.Scope, conn store.CloudConnection, region, nodeType string) error {
	offered, err := c.offerings.NodeTypeOffered(ctx, aws.Target{
		RoleARN: aws.RoleARN(conn.AccountID, conn.ID, "control-plane"), ExternalID: conn.ExternalID,
		SourceIdentity: service.UserSourceIdentity(scope.UserID), Region: region,
	}, nodeType)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrOfferingUnknown, err)
	}
	if !offered {
		return &NotOfferedError{NodeType: nodeType, Region: region}
	}

	return nil
}
