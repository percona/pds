package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/percona/pds/adapter/internal/store"
)

// Uninstalled ends the connection to a workspace after Slack said the app was
// uninstalled or its tokens revoked. It does what a console disconnect does,
// without asking Slack to revoke a token Slack already withdrew, and records it
// under the System actor. Whichever of the two notices arrives second finds no
// connection and does nothing.
func (c *SlackConnection) Uninstalled(ctx context.Context, workspaceID string) error {
	if !c.configured() {
		return ErrSlackUnavailable
	}

	lock := c.workspaceLock(workspaceID)
	lock.Lock()
	defer lock.Unlock()

	organization, err := c.workspaces.WorkspaceOrganization(ctx, workspaceID)
	if err != nil {
		if errors.Is(err, store.ErrSlackWorkspaceUnknown) {
			return nil
		}

		return fmt.Errorf("read the Slack connection: %w", err)
	}

	ctx, err = c.inOrganization(ctx, organization)
	if err != nil {
		return err
	}

	// A connection whose sealed values cannot be read is removed all the same:
	// the workspace is gone, and the name is only for the log entry.
	name := workspaceID
	if values, err := c.secrets.GetSecret(ctx, c.opts.Namespace, c.opts.SecretName); err == nil && values[slackFieldWorkspaceName] != "" {
		name = values[slackFieldWorkspaceName]
	}

	return c.remove(ctx, organization, name, ActorSystem)
}

// Known checks that a workspace and an app id name the connection that holds
// them. A workspace nobody connected and an app id that is not the one
// installed there are both ErrSlackNotConnected, so the caller cannot tell them
// apart.
func (c *SlackConnection) Known(ctx context.Context, workspaceID, appID string) error {
	if !c.configured() {
		return ErrSlackUnavailable
	}

	organization, err := c.workspaces.WorkspaceOrganization(ctx, workspaceID)
	if err != nil {
		if errors.Is(err, store.ErrSlackWorkspaceUnknown) {
			return ErrSlackNotConnected
		}

		return fmt.Errorf("read the Slack connection: %w", err)
	}

	ctx, err = c.inOrganization(ctx, organization)
	if err != nil {
		return err
	}
	values, err := c.secrets.GetSecret(ctx, c.opts.Namespace, c.opts.SecretName)
	if err != nil {
		return fmt.Errorf("read the Slack connection: %w", err)
	}
	if appID == "" || values[slackFieldAppID] != appID {
		return ErrSlackNotConnected
	}

	return nil
}

// WorkspaceName is the name Slack gave the connected workspace, or its id when
// the connection does not hold one.
func (c *SlackConnection) WorkspaceName(ctx context.Context, workspaceID string) (string, error) {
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

	ctx, err = c.inOrganization(ctx, organization)
	if err != nil {
		return "", err
	}
	values, err := c.secrets.GetSecret(ctx, c.opts.Namespace, c.opts.SecretName)
	if err != nil {
		return "", fmt.Errorf("read the Slack connection: %w", err)
	}
	if name := values[slackFieldWorkspaceName]; name != "" {
		return name, nil
	}

	return workspaceID, nil
}
