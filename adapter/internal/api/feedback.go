package api

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/percona/pds/adapter/internal/service"
)

// feedbackResponse tells the console whether it can send feedback itself and
// where people write when it cannot.
type feedbackResponse struct {
	Available bool   `json:"available"`
	Address   string `json:"address"`
}

// sendFeedbackRequest is the body behind POST /api/feedback. The sender is the
// session, never a field here.
type sendFeedbackRequest struct {
	Message string `json:"message"`
	Page    string `json:"page"`
}

// handleGetFeedback reports how feedback reaches the team.
func (s *Server) handleGetFeedback(w http.ResponseWriter, r *http.Request) {
	if s.feedback == nil {
		Respond(w, r, nil, NotImplemented("Feedback is not available on this control plane."))

		return
	}

	Respond(w, r, feedbackResponse{Available: s.feedback.Available(), Address: s.feedback.Address()}, nil)
}

// handleSendFeedback emails one message to the team.
func (s *Server) handleSendFeedback(w http.ResponseWriter, r *http.Request) {
	if s.feedback == nil {
		Respond(w, r, nil, NotImplemented("Feedback is not available on this control plane."))

		return
	}

	var req sendFeedbackRequest
	if err := s.decode(r, &req); err != nil {
		Respond(w, r, nil, err)

		return
	}

	err := s.feedback.Send(r.Context(), service.FeedbackDraft{Message: req.Message, Page: req.Page})
	if err != nil {
		Respond(w, r, nil, s.feedbackError(err))

		return
	}

	Respond(w, r, nil, nil)
}

func (s *Server) feedbackError(err error) *AppError {
	switch {
	case errors.Is(err, service.ErrFeedbackSignedOut):
		return Unauthorized("Sign in to send feedback.")
	case errors.Is(err, service.ErrFeedbackEmpty):
		return Validation("Write a message before you send it.")
	case errors.Is(err, service.ErrFeedbackTooLong):
		return Validation("Keep the message under " + strconv.Itoa(service.MaxFeedbackMessage) + " characters.")
	case errors.Is(err, service.ErrFeedbackRateLimited):
		return Validation("You have sent a lot of feedback recently. Try again in an hour.").
			WithStatus(http.StatusTooManyRequests).WithCause(err)
	case errors.Is(err, service.ErrFeedbackUnavailable):
		return NotImplemented("Feedback cannot be sent from here. Email " + s.feedback.Address() + " instead.")
	case errors.Is(err, service.ErrFeedbackNotSent):
		return Downstream("Your feedback was not sent. Try again in a moment.", err)
	default:
		return Internal("Your feedback was not sent.", err)
	}
}
