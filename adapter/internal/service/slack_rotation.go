package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	slackclient "github.com/percona/pds/adapter/internal/client/slack"
	"github.com/percona/pds/adapter/internal/store"
)

// slackRefreshMargin is how long before expiry a token is replaced. Slack's
// tokens last 12 hours, so a caller always holds one with time left to use it.
const slackRefreshMargin = 30 * time.Minute

// AccessToken returns a bot token for the Organization's workspace that is good
// for at least the refresh margin, replacing it first when it is not. Slack's
// refresh tokens work once, so the replacement is serialized per workspace and
// the new pair is saved before the new token is handed out.
//
// A refresh Slack refuses marks the connection broken and answers
// ErrSlackBroken until the workspace is connected again. A refresh that did not
// reach Slack changes nothing and the error comes back as it is.
func (c *SlackConnection) AccessToken(ctx context.Context, organization uint) (string, error) {
	if !c.configured() {
		return "", ErrSlackUnavailable
	}

	workspace, err := c.workspaces.OrganizationWorkspace(ctx, organization)
	if err != nil {
		if errors.Is(err, store.ErrSlackWorkspaceUnknown) {
			return "", ErrSlackNotConnected
		}

		return "", fmt.Errorf("read the Slack connection: %w", err)
	}

	lock := c.workspaceLock(workspace)
	lock.Lock()
	defer lock.Unlock()

	ctx, err = c.inOrganization(ctx, organization)
	if err != nil {
		return "", err
	}
	values, err := c.secrets.GetSecret(ctx, c.opts.Namespace, c.opts.SecretName)
	if err != nil {
		return "", fmt.Errorf("read the Slack connection: %w", err)
	}
	if values[slackFieldBotToken] == "" {
		return "", ErrSlackNotConnected
	}
	if values[slackFieldBrokenAt] != "" {
		return "", ErrSlackBroken
	}

	expires, _ := time.Parse(time.RFC3339, values[slackFieldExpiresAt])
	if expires.Sub(c.opts.Now()) > slackRefreshMargin {
		return values[slackFieldBotToken], nil
	}

	rotation, err := c.api.Refresh(ctx, c.opts.ClientID, c.opts.ClientSecret, values[slackFieldRefreshToken])
	if errors.Is(err, slackclient.ErrRefused) {
		// The lock is per process, so another replica may have rotated this
		// token first. Its pair is the one stored now, and is tried once before
		// the connection is given up.
		if token, rotated := c.rotatedElsewhere(ctx, values); rotated != nil {
			values = rotated
			if token != "" {
				return token, nil
			}
			rotation, err = c.api.Refresh(ctx, c.opts.ClientID, c.opts.ClientSecret, values[slackFieldRefreshToken])
		}
	}
	if err != nil {
		if errors.Is(err, slackclient.ErrRefused) {
			c.logger.WarnContext(ctx, "slack refused the token refresh", "err", err)

			return "", c.markBroken(ctx, values)
		}

		return "", fmt.Errorf("refresh the Slack token: %w", err)
	}

	err = c.secrets.PutSecret(ctx, c.opts.Namespace, c.opts.SecretName, map[string]string{
		slackFieldBotToken:     rotation.BotToken,
		slackFieldRefreshToken: rotation.RefreshToken,
		slackFieldExpiresAt:    c.opts.Now().UTC().Add(time.Duration(rotation.ExpiresIn) * time.Second).Format(time.RFC3339),
	})
	if err != nil {
		return "", fmt.Errorf("save the refreshed Slack token: %w", err)
	}

	return rotation.BotToken, nil
}

// markBroken records that Slack rejected the connection and returns
// ErrSlackBroken, or the error that kept the mark from being saved.
func (c *SlackConnection) markBroken(ctx context.Context, values map[string]string) error {
	err := c.secrets.PutSecret(ctx, c.opts.Namespace, c.opts.SecretName, map[string]string{
		slackFieldBrokenAt: c.opts.Now().UTC().Format(time.RFC3339),
	})
	if err != nil {
		return fmt.Errorf("mark the Slack connection broken: %w", err)
	}

	c.record(ctx, ActorSystem, ActionSlackBroken, OutcomeFailed, values[slackFieldWorkspaceName])

	return ErrSlackBroken
}

// WorkspaceToken is AccessToken for a workspace named by its id, which is how
// an event names the Organization it is for.
func (c *SlackConnection) WorkspaceToken(ctx context.Context, workspaceID string) (string, error) {
	if !c.configured() {
		return "", ErrSlackUnavailable
	}

	organization, err := c.workspaces.WorkspaceOrganization(ctx, workspaceID)
	if err != nil {
		if errors.Is(err, store.ErrSlackWorkspaceUnknown) {
			return "", ErrSlackNotConnected
		}

		return "", fmt.Errorf("read the Slack connection: %w", err)
	}

	return c.AccessToken(ctx, organization)
}

// rotatedElsewhere reads the connection again after a refused refresh. It
// returns the stored values when their refresh token is not the one that was
// refused, and with them the bot token when that is still good for the margin.
func (c *SlackConnection) rotatedElsewhere(ctx context.Context, refused map[string]string) (string, map[string]string) {
	stored, err := c.secrets.GetSecret(ctx, c.opts.Namespace, c.opts.SecretName)
	if err != nil || stored[slackFieldRefreshToken] == "" || stored[slackFieldRefreshToken] == refused[slackFieldRefreshToken] {
		return "", nil
	}
	expires, _ := time.Parse(time.RFC3339, stored[slackFieldExpiresAt])
	if stored[slackFieldBotToken] != "" && expires.Sub(c.opts.Now()) > slackRefreshMargin {
		return stored[slackFieldBotToken], stored
	}

	return "", stored
}
