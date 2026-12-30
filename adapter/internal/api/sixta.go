package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/percona/pds/adapter/internal/auth"
	"github.com/percona/pds/adapter/internal/engine"
	"github.com/percona/pds/adapter/internal/features"
	"github.com/percona/pds/adapter/internal/hub"
	"github.com/percona/pds/adapter/internal/service"
	"github.com/percona/pds/adapter/internal/store"
)

type putSixtaTokenRequest struct {
	Token string `json:"token" validate:"required,max=4096"`
}

// connectionsResponse is GET /api/connections: the credentials that are stored,
// and Sixta's state while the technical preview is on.
type connectionsResponse struct {
	service.ConnectionsStatus
	Sixta *service.SixtaStatus `json:"sixta,omitempty"`
}

// sixtaScope is the Organization and admin a Sixta change acts for, from the
// session. The Organization never comes from the request.
func (s *Server) sixtaScope(w http.ResponseWriter, r *http.Request) (auth.Scope, bool) {
	if s.sixta == nil {
		Respond(w, r, nil, sixtaError(service.ErrSixtaUnavailable))

		return auth.Scope{}, false
	}

	scope, ok := auth.ScopeFromContext(r.Context())
	if !ok || scope.OrganizationID == 0 {
		Respond(w, r, nil, NotFound("There is no organization to connect to Sixta here."))

		return auth.Scope{}, false
	}

	return scope, true
}

// sixtaStatus answers with the Organization's state after a change, or with
// the error the change ended in.
func (s *Server) sixtaStatus(w http.ResponseWriter, r *http.Request, organization uint, err error) {
	if err != nil {
		Respond(w, r, nil, sixtaError(err))

		return
	}

	status, err := s.sixta.Status(r.Context(), organization)
	if err != nil {
		Respond(w, r, nil, sixtaError(err))

		return
	}

	Respond(w, r, status, nil)
}

// handleSixtaEnable makes a Sixta organization for the Organization.
func (s *Server) handleSixtaEnable(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.sixtaScope(w, r)
	if !ok {
		return
	}

	s.sixtaStatus(w, r, scope.OrganizationID, s.sixta.Enable(r.Context(), scope))
}

// handleSixtaPause stops events and keeps what was found.
func (s *Server) handleSixtaPause(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.sixtaScope(w, r)
	if !ok {
		return
	}

	s.sixtaStatus(w, r, scope.OrganizationID, s.sixta.Pause(r.Context(), scope.OrganizationID))
}

// handleSixtaResume undoes a pause.
func (s *Server) handleSixtaResume(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.sixtaScope(w, r)
	if !ok {
		return
	}

	s.sixtaStatus(w, r, scope.OrganizationID, s.sixta.Resume(r.Context(), scope.OrganizationID))
}

// handleSixtaDisable revokes the token at Sixta and deletes what PDS stored.
func (s *Server) handleSixtaDisable(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.sixtaScope(w, r)
	if !ok {
		return
	}

	s.sixtaStatus(w, r, scope.OrganizationID, s.sixta.Disable(r.Context(), scope.OrganizationID))
}

// handleSixtaPasteToken stores the token a self-hosted admin pasted.
func (s *Server) handleSixtaPasteToken(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.sixtaScope(w, r)
	if !ok {
		return
	}

	var req putSixtaTokenRequest
	if err := s.decode(r, &req); err != nil {
		Respond(w, r, nil, err)

		return
	}

	s.sixtaStatus(w, r, scope.OrganizationID, s.sixta.Paste(r.Context(), scope, req.Token))
}

// handleSixtaDisconnect forgets a pasted token.
func (s *Server) handleSixtaDisconnect(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.sixtaScope(w, r)
	if !ok {
		return
	}

	s.sixtaStatus(w, r, scope.OrganizationID, s.sixta.Disconnect(r.Context(), scope.OrganizationID))
}

// handleDatabaseSixta serves what Sixta last found on a database of the Team the
// request acts in. A database of another Team is not found, as on every
// database route.
func (s *Server) handleDatabaseSixta(w http.ResponseWriter, r *http.Request) {
	if s.sixtaReads == nil {
		Respond(w, r, nil, sixtaError(service.ErrSixtaUnavailable))

		return
	}

	id := databaseID(r)
	if err := s.requireLiveDatabase(r, id); err != nil {
		Respond(w, r, nil, err)

		return
	}

	reads, err := s.sixtaReads.Latest(r.Context(), id)
	if err != nil {
		Respond(w, r, nil, sixtaError(err))

		return
	}

	Respond(w, r, reads, nil)
}

// settleSixtaReads is what a beat does to Sixta's reads once it is accepted: the
// collections it finished are stored in the background, and the reads of
// databases it no longer lists are deleted with them. A beat that could not list
// databases says nothing about them, so it deletes nothing.
func (s *Server) settleSixtaReads(ctx context.Context, beat hub.Heartbeat, prev []engine.Instance, collections []hub.SixtaCollection) {
	if s.sixtaReads == nil {
		return
	}
	if beat.OmitInstances {
		s.sixtaReads.Collected(ctx, collections)

		return
	}

	listed := listedDatabases(beat.Environment, beat.Namespace, beat.Instances)
	var kept []hub.SixtaCollection
	for _, c := range collections {
		if _, ok := listed[c.DatabaseID]; ok {
			kept = append(kept, c)
		}
	}
	s.sixtaReads.Collected(ctx, kept)

	var gone []string
	for id := range listedDatabases(beat.Environment, beat.Namespace, prev) {
		if _, ok := listed[id]; !ok {
			gone = append(gone, id)
		}
	}
	if err := s.sixtaReads.Forget(ctx, gone); err != nil {
		s.logger.WarnContext(ctx, "the sixta reads of deleted databases were not deleted",
			slog.String("environment", beat.Environment), slog.String("error", err.Error()))
	}
}

// listedDatabases is the ids of the databases an instance list names.
func listedDatabases(environment, defaultNamespace string, instances []engine.Instance) map[string]struct{} {
	out := make(map[string]struct{}, len(instances))
	for _, inst := range instances {
		name, namespace := strings.TrimSpace(inst.Name), strings.TrimSpace(inst.Namespace)
		if namespace == "" {
			namespace = strings.TrimSpace(defaultNamespace)
		}
		if name != "" && namespace != "" {
			out[hub.JoinID(environment, namespace, name)] = struct{}{}
		}
	}

	return out
}

// sixtaStatusOf reads the state the Connections page shows. It is nil while the
// technical preview is off or this control plane keeps no Sixta connections,
// so the key is absent from the answer.
func (s *Server) sixtaStatusOf(r *http.Request) (*service.SixtaStatus, error) {
	if s.sixta == nil || !s.features.Enabled(r.Context(), features.Sixta) {
		return nil, nil //nolint:nilnil // no status to show is a state, not a failure
	}

	scope, ok := auth.ScopeFromContext(r.Context())
	if !ok || scope.OrganizationID == 0 {
		return nil, nil //nolint:nilnil // a caller with no Organization has nothing connected
	}

	status, err := s.sixta.Status(r.Context(), scope.OrganizationID)
	if err != nil {
		return nil, err
	}

	return &status, nil
}

// sixtaError renders what a Sixta change can refuse. Nothing Sixta said reaches
// the customer: the cause goes to the log with the request id.
func sixtaError(err error) *AppError {
	switch {
	case errors.Is(err, service.ErrSixtaUnavailable):
		return NotImplemented("Sixta is not available on this control plane.")
	case errors.Is(err, service.ErrSixtaPartnerRequired):
		return Conflict("That is not available for this connection. Paste a token from Sixta, or disconnect it.")
	case errors.Is(err, service.ErrSixtaNotPasted):
		return Conflict("This control plane connects Sixta for you. Use Enable, Pause or Disable instead.")
	case errors.Is(err, service.ErrSixtaToken):
		return Validation("Paste the token from Sixta. It has no spaces.")
	case errors.Is(err, store.ErrSixtaConnected):
		return Conflict("Sixta is already enabled for this organization.")
	case errors.Is(err, store.ErrSixtaNotConnected):
		return Conflict("Sixta is not connected for this organization.")
	case errors.Is(err, store.ErrSixtaState):
		return Conflict("Sixta is not in a state where that is possible. Refresh and try again.")
	case errors.Is(err, service.ErrSixtaUnreachable):
		return Downstream("Sixta could not be reached. Try again in a moment.", err)
	case errors.Is(err, service.ErrSixtaRefused):
		return Downstream("Sixta did not accept that. Try again later, or contact Percona support.", err)
	case errors.Is(err, store.ErrUnsealable):
		return Downstream("The stored Sixta token cannot be read with the configured encryption key. Restore the key that sealed it, or add it to the state Secret beside the current one.", err)
	case errors.Is(err, store.ErrNotConnected):
		return Downstream("There is nowhere to store the Sixta connection yet. Try again in a moment.", err)
	default:
		return Internal("The Sixta connection did not change.", err)
	}
}
