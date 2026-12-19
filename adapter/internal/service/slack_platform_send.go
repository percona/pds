package service

import (
	"context"
	"fmt"
	"strings"
)

// slackMarkup escapes the three characters Slack's markup reads, so a name a
// person chose cannot become a mention or a link.
var slackMarkup = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

// token returns the workspace's bot token, or ErrSlackUnavailable when the
// platform was built to receive only.
func (p *SlackPlatform) token(ctx context.Context, workspaceID string) (string, error) {
	if p.messenger == nil || p.tokens == nil {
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

	user, err := p.messenger.UserInfo(ctx, token, workspaceID, userID)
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

	blocks := []map[string]any{
		slackSection(slackMarkup.Replace(text)),
		{"type": "actions", "elements": []map[string]any{slackConnectButton(link)}},
	}
	if err := p.messenger.PostEphemeral(ctx, token, to.Channel, to.UserID, to.Thread, text, blocks); err != nil {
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
	if err := p.messenger.PostMessage(ctx, token, to.Channel, to.Thread, text); err != nil {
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
			slackSection(fmt.Sprintf("Connected as %s, team %s", slackMarkup.Replace(home.Username), slackMarkup.Replace(home.Team))),
			{"type": "actions", "elements": []map[string]any{{
				"type": "button", "text": map[string]any{"type": "plain_text", "text": "Disconnect"}, "action_id": slackActionDisconnect,
			}}},
		}
	} else {
		text := home.Notice
		if text == "" {
			text = chatConnectPrompt
		}
		blocks = []map[string]any{slackSection(slackMarkup.Replace(text))}
		if home.ConnectURL != "" {
			blocks = append(blocks, map[string]any{"type": "actions", "elements": []map[string]any{slackConnectButton(home.ConnectURL)}})
		}
	}

	if err := p.messenger.PublishHome(ctx, token, userID, map[string]any{"type": "home", "blocks": blocks}); err != nil {
		return fmt.Errorf("publish the home view: %w", err)
	}

	return nil
}

func slackSection(text string) map[string]any {
	return map[string]any{"type": "section", "text": map[string]any{"type": "mrkdwn", "text": text}}
}

func slackConnectButton(link string) map[string]any {
	return map[string]any{
		"type": "button", "text": map[string]any{"type": "plain_text", "text": "Connect"},
		"url": link, "action_id": slackActionConnect, "style": "primary",
	}
}
