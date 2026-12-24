package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/percona/pds/adapter/internal/auth"
	"github.com/percona/pds/adapter/internal/client/sixta"
	"github.com/percona/pds/adapter/internal/log"
	"github.com/percona/pds/adapter/internal/store"
)

// Sixta connection errors the HTTP layer maps onto the API error contract. The
// store's own errors (store.ErrSixtaNotConnected, store.ErrSixtaConnected and
// store.ErrSixtaState) pass through unchanged.
var (
	// ErrSixtaUnavailable means this control plane keeps no Sixta connections,
	// as when it has no database.
	ErrSixtaUnavailable = errors.New("sixta is not available on this control plane")
	// ErrSixtaPartnerRequired means the change needs the partner credential,
	// which only the Percona-hosted control plane holds, or a connection that
	// the control plane made itself.
	ErrSixtaPartnerRequired = errors.New("the change needs the sixta partner credential")
	// ErrSixtaNotPasted means a paste or a disconnect was asked of a connection
	// the control plane makes and breaks itself.
	ErrSixtaNotPasted = errors.New("the connection is not a pasted token")
	// ErrSixtaToken means a pasted token is empty, has spaces in it or is too long.
	ErrSixtaToken = errors.New("that is not a sixta token")
	// ErrSixtaNotEnabled means reads are not running for the Organization: it
	// has no connection, or the connection is paused or disabled.
	ErrSixtaNotEnabled = errors.New("sixta is not enabled for the organization")
	// ErrSixtaUnreachable means the partner API did not answer.
	ErrSixtaUnreachable = errors.New("sixta did not answer")
	// ErrSixtaRefused means the partner API answered and did not do it.
	ErrSixtaRefused = errors.New("sixta did not do that")
)

// States the Sixta card shows. The rest are the store's: enabled, paused and
// disabled.
const SixtaNotConnected = "not_connected"

// How an Organization gets connected on this control plane.
const (
	// SixtaModePartner is the Percona-hosted control plane: Enable creates the
	// Sixta organization.
	SixtaModePartner = "partner"
	// SixtaModePaste is a self-hosted control plane: an admin pastes a token.
	SixtaModePaste = "paste"
)

// maxSixtaToken bounds a pasted token. Real ones are far shorter.
const maxSixtaToken = 4096

// SixtaStore is the Organization scoped database the connections live in. The
// store's Sixta satisfies it, and tests pass an in-memory one.
type SixtaStore interface {
	Get(ctx context.Context, organization uint) (store.SixtaConnection, error)
	Token(ctx context.Context, organization uint) (string, error)
	Connect(ctx context.Context, in store.SixtaConnect) error
	Transition(ctx context.Context, organization uint, from []string, to string, now time.Time) error
	SaveAllowance(ctx context.Context, organization uint, a store.SixtaAllowance, now time.Time) error
	Remove(ctx context.Context, organization uint) error
}

// SixtaOptions configures the Sixta service.
type SixtaOptions struct {
	// Partner is whether this control plane holds the partner credential.
	Partner bool
	// Install names this PDS install in the external id of each Sixta
	// organization it creates. Sixta holds one active organization per external
	// id and partner credential, so two installs sharing a credential would
	// otherwise collide on the same Organization number. Empty sends the number
	// alone.
	Install string
	// PurgeReads deletes what PDS stored from Sixta's reads for the
	// Organization. Nil until reads are stored.
	PurgeReads func(ctx context.Context, organization uint) error
	// Now is the clock. Nil means time.Now.
	Now func() time.Time
}

// Sixta connects an Organization to Sixta Connect. It is the only holder of the
// Organization token: callers ask it to make a call and never see the token.
type Sixta struct {
	state    SixtaStore
	client   *sixta.Client
	recorder ActivityRecorder
	opts     SixtaOptions
}

// NewSixta returns the Sixta service. The recorder takes the activity a change
// leaves, and may be nil.
func NewSixta(state SixtaStore, client *sixta.Client, recorder ActivityRecorder, opts SixtaOptions) *Sixta {
	if opts.Now == nil {
		opts.Now = time.Now
	}

	return &Sixta{state: state, client: client, recorder: recorder, opts: opts}
}

// SixtaStatus is what the Connections page shows for Sixta. It never carries
// the token.
type SixtaStatus struct {
	// Mode is how an admin connects here: enable (partner) or paste.
	Mode string `json:"mode"`
	// State is not_connected, enabled, paused or disabled.
	State string `json:"state"`
	// Source is partner or pasted. Empty when not connected.
	Source    string          `json:"source,omitempty"`
	EnabledBy string          `json:"enabledBy,omitempty"`
	EnabledAt *time.Time      `json:"enabledAt,omitempty"`
	Allowance *SixtaAllowance `json:"allowance,omitempty"`
}

// SixtaAllowance is the latest monthly allowance of full reads Sixta reported.
type SixtaAllowance struct {
	Used     int        `json:"used"`
	Limit    int        `json:"limit"`
	ResetsAt *time.Time `json:"resetsAt,omitempty"`
	// Synthesis is whether full reads remain, which is whether the allowance
	// is not yet spent.
	Synthesis      bool   `json:"synthesis"`
	TalkToSixtaURL string `json:"talkToSixtaUrl,omitempty"`
}

func (s *Sixta) mode() string {
	if s.opts.Partner {
		return SixtaModePartner
	}

	return SixtaModePaste
}

// Status reports the Organization's connection.
func (s *Sixta) Status(ctx context.Context, organization uint) (SixtaStatus, error) {
	if s == nil {
		return SixtaStatus{}, ErrSixtaUnavailable
	}

	status := SixtaStatus{Mode: s.mode(), State: SixtaNotConnected}
	row, err := s.state.Get(ctx, organization)
	if errors.Is(err, store.ErrSixtaNotConnected) {
		return status, nil
	}
	if err != nil {
		return SixtaStatus{}, err
	}

	enabledAt := row.EnabledAt
	status.State, status.Source, status.EnabledBy, status.EnabledAt = row.State, row.Source, row.EnabledBy, &enabledAt
	if row.AllowanceAt != nil {
		status.Allowance = &SixtaAllowance{
			Used: row.AllowanceUsed, Limit: row.AllowanceLimit, ResetsAt: row.AllowanceResetsAt,
			Synthesis: row.AllowanceUsed < row.AllowanceLimit, TalkToSixtaURL: row.AllowanceTalkURL,
		}
	}

	return status, nil
}

// Enable creates a Sixta organization for the Organization and stores its
// token. The scope is the admin who clicked.
func (s *Sixta) Enable(ctx context.Context, scope auth.Scope) error {
	if s == nil {
		return ErrSixtaUnavailable
	}

	err := s.enable(ctx, scope)
	s.record(ctx, ActionSixtaEnable, "Sixta was enabled for the organization.", err)

	return err
}

func (s *Sixta) enable(ctx context.Context, scope auth.Scope) error {
	if !s.opts.Partner {
		return ErrSixtaPartnerRequired
	}

	// Refuse before making a Sixta organization. The store refuses again on
	// the write, for a second click that gets past this one.
	row, err := s.state.Get(ctx, scope.OrganizationID)
	switch {
	case err == nil && (row.State == store.SixtaEnabled || row.State == store.SixtaPaused):
		return store.ErrSixtaConnected
	case err != nil && !errors.Is(err, store.ErrSixtaNotConnected):
		return err
	}

	name := strings.TrimSpace(scope.OrganizationName)
	if name == "" {
		name = "Organization " + strconv.FormatUint(uint64(scope.OrganizationID), 10)
	}
	created, err := s.client.CreateOrganization(ctx, sixta.CreateOrganizationInput{
		Name: name, ExternalID: sixtaExternalID(s.opts.Install, scope.OrganizationID),
	})
	if err != nil {
		return partnerError(err)
	}

	err = s.state.Connect(ctx, store.SixtaConnect{
		OrganizationID: scope.OrganizationID, Source: store.SixtaSourcePartner, SixtaOrganizationID: created.ID,
		Token: created.Token, EnabledBy: scope.UserName, Now: s.opts.Now(),
	})
	if err != nil {
		// A token nobody holds is revoked rather than left working.
		s.revokeQuietly(ctx, created.ID)

		return err
	}

	return nil
}

// sixtaExternalID is the external id of an Organization's Sixta organization:
// the install and the Organization's number, such as pds.example.com/7.
func sixtaExternalID(install string, organization uint) string {
	number := strconv.FormatUint(uint64(organization), 10)
	if install == "" {
		return number
	}

	return install + "/" + number
}

// Pause stops events for the Organization and keeps what was found. Sixta
// answers a paused organization's reads with a conflict until it is resumed.
func (s *Sixta) Pause(ctx context.Context, organization uint) error {
	if s == nil {
		return ErrSixtaUnavailable
	}

	err := s.toggle(ctx, organization, store.SixtaEnabled, store.SixtaPaused, s.client.PauseOrganization)
	s.record(ctx, ActionSixtaPause, "Sixta was paused for the organization.", err)

	return err
}

// Resume undoes a pause.
func (s *Sixta) Resume(ctx context.Context, organization uint) error {
	if s == nil {
		return ErrSixtaUnavailable
	}

	err := s.toggle(ctx, organization, store.SixtaPaused, store.SixtaEnabled, s.client.ResumeOrganization)
	s.record(ctx, ActionSixtaResume, "Sixta was resumed for the organization.", err)

	return err
}

// toggle tells Sixta, and only then moves the state, so a Sixta that did not
// answer leaves both as they were.
func (s *Sixta) toggle(
	ctx context.Context, organization uint, from, to string,
	atSixta func(ctx context.Context, sixtaOrganizationID string) error,
) error {
	row, err := s.partnerConnection(ctx, organization, from)
	if err != nil {
		return err
	}
	if err := atSixta(ctx, row.SixtaOrganizationID); err != nil {
		return partnerError(err)
	}

	return s.state.Transition(ctx, organization, []string{from}, to, s.opts.Now())
}

// Disable revokes the token at Sixta, which deletes what Sixta holds, then
// deletes what PDS stored from Sixta's reads. History lines stay. The reads go
// only once the revoke has landed, so a failed revoke can be tried again.
func (s *Sixta) Disable(ctx context.Context, organization uint) error {
	if s == nil {
		return ErrSixtaUnavailable
	}

	err := s.disable(ctx, organization)
	s.record(ctx, ActionSixtaDisable, "Sixta was disabled for the organization.", err)

	return err
}

func (s *Sixta) disable(ctx context.Context, organization uint) error {
	row, err := s.partnerConnection(ctx, organization, store.SixtaEnabled, store.SixtaPaused)
	if err != nil {
		return err
	}
	if err := s.revoke(ctx, row.SixtaOrganizationID); err != nil {
		return err
	}
	if err := s.purge(ctx, organization); err != nil {
		return err
	}

	return s.state.Transition(ctx, organization, []string{store.SixtaEnabled, store.SixtaPaused}, store.SixtaDisabled, s.opts.Now())
}

// partnerConnection reads the connection of a change only the control plane
// that made it can make: it has to be the partner's own, in one of the states
// the change starts from.
func (s *Sixta) partnerConnection(ctx context.Context, organization uint, from ...string) (store.SixtaConnection, error) {
	row, err := s.state.Get(ctx, organization)
	if err != nil {
		return store.SixtaConnection{}, err
	}
	if !s.opts.Partner || row.Source != store.SixtaSourcePartner {
		return store.SixtaConnection{}, ErrSixtaPartnerRequired
	}
	if !slices.Contains(from, row.State) {
		return store.SixtaConnection{}, store.ErrSixtaState
	}

	return row, nil
}

// revoke ends a Sixta organization. One Sixta no longer knows is revoked
// already.
func (s *Sixta) revoke(ctx context.Context, sixtaOrganizationID string) error {
	if err := s.client.RevokeOrganization(ctx, sixtaOrganizationID); err != nil && !errors.Is(err, sixta.ErrNotFound) {
		return partnerError(err)
	}

	return nil
}

// Paste stores a token an admin pasted from Sixta. Nothing is sent to Sixta: a
// token Sixta refuses is found on the first read, which disables the connection.
func (s *Sixta) Paste(ctx context.Context, scope auth.Scope, token string) error {
	if s == nil {
		return ErrSixtaUnavailable
	}

	err := s.paste(ctx, scope, strings.TrimSpace(token))
	s.record(ctx, ActionSixtaPaste, "A Sixta token was pasted for the organization.", err)

	return err
}

func (s *Sixta) paste(ctx context.Context, scope auth.Scope, token string) error {
	if s.opts.Partner {
		return ErrSixtaNotPasted
	}
	if token == "" || len(token) > maxSixtaToken || strings.ContainsAny(token, " \t\r\n") {
		return ErrSixtaToken
	}

	return s.state.Connect(ctx, store.SixtaConnect{
		OrganizationID: scope.OrganizationID, Source: store.SixtaSourcePasted, Token: token,
		EnabledBy: scope.UserName, Now: s.opts.Now(), Replace: true,
	})
}

// Disconnect forgets a pasted token and deletes what PDS stored from its reads.
// There is no partner credential to revoke it with: the token is the
// customer's own at Sixta.
func (s *Sixta) Disconnect(ctx context.Context, organization uint) error {
	if s == nil {
		return ErrSixtaUnavailable
	}

	err := s.disconnect(ctx, organization)
	s.record(ctx, ActionSixtaDisconnect, "Sixta was disconnected from the organization.", err)

	return err
}

func (s *Sixta) disconnect(ctx context.Context, organization uint) error {
	row, err := s.state.Get(ctx, organization)
	if err != nil {
		return err
	}
	if row.Source != store.SixtaSourcePasted {
		return ErrSixtaNotPasted
	}
	if err := s.purge(ctx, organization); err != nil {
		return err
	}

	return s.state.Remove(ctx, organization)
}

// RemoveOrganization ends the Organization's Sixta connection for good, when a
// PDS Organization is deleted. A Sixta organization the control plane made is
// revoked first, and the row stays if that fails, so the token is not forgotten
// while it still works. It is the call whatever deletes an Organization makes.
func (s *Sixta) RemoveOrganization(ctx context.Context, organization uint) error {
	if s == nil {
		return nil
	}

	row, err := s.state.Get(ctx, organization)
	if errors.Is(err, store.ErrSixtaNotConnected) {
		return nil
	}
	if err != nil {
		return err
	}

	if row.Source == store.SixtaSourcePartner && (row.State == store.SixtaEnabled || row.State == store.SixtaPaused) {
		if !s.opts.Partner {
			return ErrSixtaPartnerRequired
		}
		if err := s.revoke(ctx, row.SixtaOrganizationID); err != nil {
			return err
		}
	}
	if err := s.purge(ctx, organization); err != nil {
		return err
	}

	return s.state.Remove(ctx, organization)
}

// Enabled reports whether reads may run for the Organization: it is connected
// and neither paused nor disabled. Events check it before collecting anything.
func (s *Sixta) Enabled(ctx context.Context, organization uint) (bool, error) {
	if s == nil {
		return false, nil
	}

	row, err := s.state.Get(ctx, organization)
	if errors.Is(err, store.ErrSixtaNotConnected) {
		return false, nil
	}
	if err != nil {
		return false, err
	}

	return row.State == store.SixtaEnabled, nil
}

// CallTool runs one Sixta Connect tool as the Organization. It is the one place
// the Organization token is read, so a refusal moves the connection to disabled
// and the allowance Sixta reports is kept, whoever made the call. Errors keep
// the client's sentinels for the caller to match, and never carry the token.
func (s *Sixta) CallTool(ctx context.Context, organization uint, call sixta.ToolCall) (*sixta.Result, error) {
	if s == nil {
		return nil, ErrSixtaUnavailable
	}

	if enabled, err := s.Enabled(ctx, organization); err != nil {
		return nil, err
	} else if !enabled {
		return nil, ErrSixtaNotEnabled
	}

	token, err := s.state.Token(ctx, organization)
	if errors.Is(err, store.ErrSixtaNotConnected) {
		return nil, ErrSixtaNotEnabled
	}
	if err != nil {
		return nil, err
	}

	result, err := s.client.CallTool(ctx, token, call)
	if errors.Is(err, sixta.ErrInvalidToken) {
		s.tokenRefused(ctx, organization)

		return nil, err
	}
	if err != nil {
		return nil, err
	}

	if result != nil && result.Allowance != nil {
		a := result.Allowance
		err := s.state.SaveAllowance(ctx, organization, store.SixtaAllowance{
			Used: a.Used, Limit: a.Limit, ResetsAt: a.ResetsAt, TalkToSixtaURL: a.TalkToSixtaURL,
		}, s.opts.Now())
		if err != nil {
			log.FromContext(ctx).Warn("the sixta allowance was not kept", "organization", organization, "error", err)
		}
	}

	return result, nil
}

// tokenRefused moves a connection Sixta no longer accepts to disabled and
// deletes its reads. Nobody clicked, so the system is the actor.
func (s *Sixta) tokenRefused(ctx context.Context, organization uint) {
	ctx = context.WithoutCancel(ctx)

	err := s.state.Transition(ctx, organization, []string{store.SixtaEnabled, store.SixtaPaused}, store.SixtaDisabled, s.opts.Now())
	if err != nil {
		if !errors.Is(err, store.ErrSixtaState) && !errors.Is(err, store.ErrSixtaNotConnected) {
			log.FromContext(ctx).Warn("a refused sixta token did not disable the connection", "organization", organization, "error", err)
		}

		return
	}
	if err := s.purge(ctx, organization); err != nil {
		log.FromContext(ctx).Warn("the sixta reads of a refused token were not deleted", "organization", organization, "error", err)
	}

	if s.recorder != nil {
		s.recorder.Record(ctx, ActivityEvent{
			Actor: ActorSystem, Action: ActionSixtaDisable, Target: sixtaTarget, Outcome: OutcomeSucceeded,
			Detail: "Sixta refused the stored token, so Sixta was disabled.",
		})
	}
}

func (s *Sixta) purge(ctx context.Context, organization uint) error {
	if s.opts.PurgeReads == nil {
		return nil
	}
	if err := s.opts.PurgeReads(ctx, organization); err != nil {
		return fmt.Errorf("delete the stored sixta reads: %w", err)
	}

	return nil
}

// revokeQuietly revokes a Sixta organization the control plane could not keep
// the token of. It runs after the request may have ended, and a failure is
// logged: the caller is already reporting the error that led here.
func (s *Sixta) revokeQuietly(ctx context.Context, id string) {
	ctx = context.WithoutCancel(ctx)

	if err := s.client.RevokeOrganization(ctx, id); err != nil {
		log.FromContext(ctx).Warn("a sixta organization that was not kept could not be revoked", "sixtaOrganization", id, "error", err)
	}
}

const sixtaTarget = "sixta"

// record hands one Sixta change to the activity log, if one was wired. The
// detail is a fixed sentence: nothing Sixta or the admin sent reaches it.
func (s *Sixta) record(ctx context.Context, action, detail string, err error) {
	if s.recorder == nil {
		return
	}

	event := ActivityEvent{Action: action, Target: sixtaTarget, Outcome: OutcomeSucceeded, Detail: detail}
	if err != nil {
		event.Outcome, event.Detail, event.Error = OutcomeFailed, "", err.Error()
	}

	s.recorder.Record(ctx, event)
}

// partnerError sorts a failed partner call into a Sixta that did not answer and
// one that did and said no, keeping the cause for the log.
func partnerError(err error) error {
	if errors.Is(err, sixta.ErrUnavailable) {
		return fmt.Errorf("%w: %v", ErrSixtaUnreachable, err)
	}

	return fmt.Errorf("%w: %v", ErrSixtaRefused, err)
}
