package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/percona/pds/adapter/internal/features"
	"github.com/percona/pds/adapter/internal/service"
)

// slackPage is the console page the callback sends the browser back to. The
// result rides in the query as a code, and the page owns the sentences.
const slackPage = "/app/connectors?tab=slack"

// Results the callback reports to the Slack connection page.
const (
	slackConnected = "connected"
	slackNotSaved  = "not_saved"
	slackTaken     = "taken"
)

// handleSlackStatus reports whether Slack can be connected and whether it is.
// It answers whatever the flag is, so the page can say why Add to Slack is not
// offered instead of reading a refusal. A turned off flag hides a connection
// along with the button.
func (s *Server) handleSlackStatus(w http.ResponseWriter, r *http.Request) {
	status, err := s.slack.Status(r.Context())
	if err != nil {
		Respond(w, r, nil, Internal("The Slack connection could not be read.", err))

		return
	}
	if status.Available && !s.features.Enabled(r.Context(), features.Slack) {
		status = service.SlackStatus{Reason: service.SlackTurnedOff}
	}

	Respond(w, r, status, nil)
}

// handleSlackInstall starts Add to Slack and answers where to send the
// browser. It is a POST so a link on another site cannot start one.
func (s *Server) handleSlackInstall(w http.ResponseWriter, r *http.Request) {
	to, err := s.slack.StartInstall(r.Context(), sessionCookie(r))
	if err != nil {
		Respond(w, r, nil, slackError(err))

		return
	}

	Respond(w, r, map[string]string{"url": to}, nil)
}

// handleSlackCallback finishes Add to Slack. The browser is mid navigation, so
// every outcome goes back to the console page with a code, never to a JSON
// body.
func (s *Server) handleSlackCallback(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()

	result := slackConnected
	if query.Get("error") != "" {
		result = slackNotSaved
	} else if err := s.slack.CompleteInstall(r.Context(), sessionCookie(r), query.Get("state"), query.Get("code")); err != nil {
		result = slackNotSaved
		switch {
		case errors.Is(err, service.ErrSlackWorkspaceTaken):
			result = slackTaken
		case errors.Is(err, service.ErrSlackNotSaved), errors.Is(err, service.ErrSlackAlreadyConnected):
		default:
			s.logger.ErrorContext(r.Context(), "slack install could not be saved", "err", err)
		}
	}

	http.Redirect(w, r, slackPage+"&slack="+result, http.StatusFound)
}

// handleSlackDisconnect revokes the token with Slack and removes the connection.
func (s *Server) handleSlackDisconnect(w http.ResponseWriter, r *http.Request) {
	if err := s.slack.Disconnect(r.Context()); err != nil {
		Respond(w, r, nil, slackError(err))

		return
	}

	Respond(w, r, nil, nil)
}

// handleSlackInbound takes one of Slack's signed requests. A refusal is a bare
// 401 and the reason goes to the log alone, so a caller learns nothing about
// which check it failed.
func (s *Server) handleSlackInbound(w http.ResponseWriter, r *http.Request) {
	if s.slackInbound == nil {
		w.WriteHeader(http.StatusUnauthorized)

		return
	}

	ack, err := s.slackInbound.Receive(r.Context(), r.Header, r.Body)
	switch {
	case errors.Is(err, service.ErrChatRefused):
		w.WriteHeader(http.StatusUnauthorized)
	case errors.Is(err, service.ErrChatInboundBusy):
		w.WriteHeader(http.StatusServiceUnavailable)
	case err != nil:
		Respond(w, r, nil, Internal("The Slack request could not be handled.", err))
	case ack.Challenge != "":
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"challenge": ack.Challenge})
	default:
		w.WriteHeader(http.StatusOK)
	}
}

// handleSlackChannels lists the channels the app was invited to.
func (s *Server) handleSlackChannels(w http.ResponseWriter, r *http.Request) {
	channels, err := s.slack.Channels(r.Context())
	if err != nil {
		Respond(w, r, nil, slackError(err))

		return
	}

	Respond(w, r, channels, nil)
}

// handleSlackMappings lists every Team with the channel it is mapped to.
func (s *Server) handleSlackMappings(w http.ResponseWriter, r *http.Request) {
	mappings, err := s.slack.Mappings(r.Context())
	if err != nil {
		Respond(w, r, nil, slackError(err))

		return
	}

	Respond(w, r, mappings, nil)
}

type slackMapRequest struct {
	ChannelID     string   `json:"channelId"`
	Events        []string `json:"events"`
	ConfirmShared bool     `json:"confirmShared"`
}

// handleSlackMapTeam maps a Team to a channel, or changes its channel or events.
func (s *Server) handleSlackMapTeam(w http.ResponseWriter, r *http.Request) {
	team, err := strconv.ParseUint(chi.URLParam(r, "team"), 10, 32)
	if err != nil {
		Respond(w, r, nil, NotFound("That team does not exist."))

		return
	}

	var req slackMapRequest
	if err := s.decode(r, &req); err != nil {
		Respond(w, r, nil, err)

		return
	}

	err = s.slack.MapTeam(r.Context(), service.SlackMapInput{
		TeamID: uint(team), ChannelID: strings.TrimSpace(req.ChannelID), Events: req.Events, ConfirmShared: req.ConfirmShared,
	})
	if err != nil {
		Respond(w, r, nil, slackError(err))

		return
	}

	Respond(w, r, nil, nil)
}

// handleSlackUnmapTeam stops a Team's alerts going to its channel.
func (s *Server) handleSlackUnmapTeam(w http.ResponseWriter, r *http.Request) {
	team, err := strconv.ParseUint(chi.URLParam(r, "team"), 10, 32)
	if err != nil {
		Respond(w, r, nil, NotFound("That team does not exist."))

		return
	}

	if err := s.slack.UnmapTeam(r.Context(), uint(team)); err != nil {
		Respond(w, r, nil, slackError(err))

		return
	}

	Respond(w, r, nil, nil)
}

func slackError(err error) error {
	switch {
	case errors.Is(err, service.ErrSlackChannelNotInvited):
		return Validation("The app is not in that channel. In Slack, open the channel and run /invite @PDS, then try again.")
	case errors.Is(err, service.ErrSlackChannelShared):
		return Conflict("Members of this channel will see both teams' alerts.")
	case errors.Is(err, service.ErrSlackTeamUnknown):
		return NotFound("That team does not exist.")
	case errors.Is(err, service.ErrSlackRestoreEvent):
		return Validation("Failed restores cannot be sent to a channel yet. Choose other events.")
	case errors.Is(err, service.ErrSlackEvents):
		return Validation("Choose at least one event.")
	case errors.Is(err, service.ErrSlackNotMapped):
		return NotFound("That team has no channel.")
	case errors.Is(err, service.ErrSlackBroken):
		return Downstream("Slack stopped responding to PDS. Reconnect Slack.", err)
	case errors.Is(err, service.ErrSlackChannels):
		return Downstream("Slack did not list its channels. Try again in a moment.", err)
	case errors.Is(err, service.ErrSlackUnavailable):
		return NotImplemented("Slack is not available on this control plane.")
	case errors.Is(err, service.ErrSlackForbidden):
		return Forbidden("Only an organization admin can do that.")
	case errors.Is(err, service.ErrSlackNotConnected):
		return NotFound("This organization has no Slack connection.")
	case errors.Is(err, service.ErrSlackRevoke):
		return Downstream("Slack did not revoke the connection. Try again in a moment.", err)
	default:
		return Internal("The Slack connection could not be changed.", err)
	}
}
