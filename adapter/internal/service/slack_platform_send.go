package service

import (
	"context"
	"errors"
	"fmt"
	"strings"

	slackclient "github.com/percona/pds/adapter/internal/client/slack"
)

// token returns the workspace's bot token, or ErrSlackUnavailable when the
// platform was built without a way to send as the workspace.
func (p *SlackPlatform) token(ctx context.Context, workspaceID string) (string, error) {
	if p.people == nil || p.tokens == nil {
		return "", ErrSlackUnavailable
	}

	token, err := p.tokens.WorkspaceToken(ctx, workspaceID)
	if err != nil {
		return "", fmt.Errorf("get the Slack token: %w", err)
	}

	return token, nil
}

// Person reads the account from Slack.
func (p *SlackPlatform) Person(ctx context.Context, workspaceID, userID string) (ChatPerson, error) {
	token, err := p.token(ctx, workspaceID)
	if err != nil {
		return ChatPerson{}, err
	}

	user, err := p.people.UserInfo(ctx, token, workspaceID, userID)
	if err != nil {
		return ChatPerson{}, fmt.Errorf("read the Slack account: %w", err)
	}

	return ChatPerson{DisplayName: user.DisplayName, Email: user.Email, Member: user.Member}, nil
}

// OfferConnect posts a message only the person sees, with a Connect button that
// opens the link.
func (p *SlackPlatform) OfferConnect(ctx context.Context, to ChatTarget, text, link string) error {
	token, err := p.token(ctx, to.WorkspaceID)
	if err != nil {
		return err
	}

	message := slackMessage(ChatCard{Text: text, Button: &ChatButton{Label: "Connect", URL: link}})
	message.Text = text
	if err := p.people.PostEphemeral(ctx, token, to.Channel, to.UserID, to.Thread, message); err != nil {
		return fmt.Errorf("offer the Connect button: %w", err)
	}

	return nil
}

// Say posts one message in the thread.
func (p *SlackPlatform) Say(ctx context.Context, to ChatTarget, text string) error {
	token, err := p.token(ctx, to.WorkspaceID)
	if err != nil {
		return err
	}
	if _, err := p.people.PostMessage(ctx, token, to.Channel, to.Thread, slackclient.Message{Text: text}); err != nil {
		return fmt.Errorf("post to Slack: %w", err)
	}

	return nil
}

// ShowHome publishes the person's home view: who they are connected as with a
// Disconnect button, or how to connect.
func (p *SlackPlatform) ShowHome(ctx context.Context, workspaceID, userID string, home ChatHome) error {
	token, err := p.token(ctx, workspaceID)
	if err != nil {
		return err
	}

	var blocks []map[string]any
	if home.Linked {
		blocks = []map[string]any{
			slackText(fmt.Sprintf("Connected as %s, team %s", home.Username, home.Team)),
			{"type": "actions", "elements": []map[string]any{{
				"type": "button", "text": map[string]any{"type": "plain_text", "text": "Disconnect"}, "action_id": slackActionDisconnect,
			}}},
		}
	} else {
		text := home.Notice
		if text == "" {
			text = chatConnectPrompt
		}
		blocks = []map[string]any{slackText(text)}
		if home.ConnectURL != "" {
			blocks = append(blocks, slackMessage(ChatCard{Button: &ChatButton{Label: "Connect", URL: home.ConnectURL}}).Blocks...)
		}
	}

	if err := p.people.PublishHome(ctx, token, userID, map[string]any{"type": "home", "blocks": blocks}); err != nil {
		return fmt.Errorf("publish the home view: %w", err)
	}

	return nil
}

// slackText is a section of plain text, which Slack does not read for links,
// mentions or formatting, so a name a person chose cannot become any of them.
func slackText(text string) map[string]any {
	return slackMessage(ChatCard{Text: text}).Blocks[0]
}

// SetStatus shows the status line under the thread.
func (p *SlackPlatform) SetStatus(ctx context.Context, to ChatTarget, status string) error {
	token, err := p.token(ctx, to.WorkspaceID)
	if err != nil {
		return err
	}
	if err := p.people.SetThreadStatus(ctx, token, to.Channel, to.Thread, status); err != nil {
		return agentError("set the status", err)
	}

	return nil
}

// OpenStream starts a streamed message in the thread.
func (p *SlackPlatform) OpenStream(ctx context.Context, to ChatTarget) (ChatStream, error) {
	token, err := p.token(ctx, to.WorkspaceID)
	if err != nil {
		return nil, err
	}
	ts, err := p.people.StartStream(ctx, token, to.Channel, to.Thread, to.WorkspaceID, to.UserID)
	if err != nil {
		return nil, agentError("start the reply", err)
	}

	return &slackStream{people: p.people, token: token, workspace: to.WorkspaceID, channel: to.Channel, ts: ts}, nil
}

// ResumeStream finds a streamed message by the workspace, channel and timestamp
// its Ref gave.
func (p *SlackPlatform) ResumeStream(ctx context.Context, ref string) (ChatStream, error) {
	parts := strings.Split(ref, "/")
	if len(parts) != 3 {
		return nil, errors.New("the stream reference is not one this app gave out")
	}
	token, err := p.token(ctx, parts[0])
	if err != nil {
		return nil, err
	}

	return &slackStream{people: p.people, token: token, workspace: parts[0], channel: parts[1], ts: parts[2]}, nil
}

func agentError(what string, err error) error {
	if errors.Is(err, slackclient.ErrNoAgentExperience) {
		return fmt.Errorf("%s: %w", what, ErrChatNoAgentExperience)
	}

	return fmt.Errorf("%s: %w", what, err)
}

// slackStream is a message Slack streams text into.
type slackStream struct {
	people    SlackPeople
	token     string
	workspace string
	channel   string
	ts        string
}

// Ref is the workspace, channel and timestamp that find the message again.
func (s *slackStream) Ref() string { return s.workspace + "/" + s.channel + "/" + s.ts }

// slackEscaper writes the three characters Slack reads as markup the way Slack
// asks for them to be shown, so a streamed answer cannot mention anyone.
var slackEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

// Append adds text to the message.
func (s *slackStream) Append(ctx context.Context, text string) error {
	if err := s.people.AppendStream(ctx, s.token, s.channel, s.ts, slackEscaper.Replace(text)); err != nil {
		return fmt.Errorf("stream the reply: %w", err)
	}

	return nil
}

// Stop ends the message.
func (s *slackStream) Stop(ctx context.Context) error {
	if err := s.people.StopStream(ctx, s.token, s.channel, s.ts); err != nil {
		return fmt.Errorf("end the reply: %w", err)
	}

	return nil
}

// PostCard posts a card in the person's conversation.
func (p *SlackPlatform) PostCard(ctx context.Context, to ChatTarget, card ChatCard) (string, error) {
	token, err := p.token(ctx, to.WorkspaceID)
	if err != nil {
		return "", err
	}
	ref, err := p.people.PostMessage(ctx, token, to.Channel, to.Thread, slackMessage(card))
	if err != nil {
		return "", fmt.Errorf("post to Slack: %w", err)
	}

	return ref, nil
}

// UpdateCard edits a card PostCard posted.
func (p *SlackPlatform) UpdateCard(ctx context.Context, to ChatTarget, ref string, card ChatCard) error {
	token, err := p.token(ctx, to.WorkspaceID)
	if err != nil {
		return err
	}

	return p.Update(ctx, token, to.Channel, ref, card)
}

// Whisper posts a line only the person sees.
func (p *SlackPlatform) Whisper(ctx context.Context, to ChatTarget, text string) error {
	token, err := p.token(ctx, to.WorkspaceID)
	if err != nil {
		return err
	}
	if err := p.people.PostEphemeral(ctx, token, to.Channel, to.UserID, to.Thread, slackclient.Message{Text: text}); err != nil {
		return fmt.Errorf("whisper in Slack: %w", err)
	}

	return nil
}
