package service

import (
	"context"
	"fmt"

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
