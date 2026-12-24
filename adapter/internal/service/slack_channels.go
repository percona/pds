package service

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/percona/pds/adapter/internal/auth"
	"github.com/percona/pds/adapter/internal/store"
)

// Channel mapping errors the HTTP layer maps onto the API error contract.
var (
	// ErrSlackChannelNotInvited means the channel is not one the app is in.
	ErrSlackChannelNotInvited = errors.New("the Slack app is not in that channel")
	// ErrSlackChannelShared means another Team already uses the channel and the
	// admin has not confirmed sharing it.
	ErrSlackChannelShared = errors.New("another team already uses that channel")
	// ErrSlackTeamUnknown means the Organization has no such Team.
	ErrSlackTeamUnknown = errors.New("the organization has no such team")
	// ErrSlackEvents means the mapping names no events or an unknown one.
	ErrSlackEvents = errors.New("choose at least one known event")
	// ErrSlackRestoreEvent means the mapping asks for failed restores, which no
	// environment reports yet.
	ErrSlackRestoreEvent = errors.New("failed restores are not reported yet")
	// ErrSlackNotMapped means the Team has no channel to remove.
	ErrSlackNotMapped = errors.New("the team has no channel mapping")
	// ErrSlackChannels means Slack would not list the channels.
	ErrSlackChannels = errors.New("slack did not list its channels")
)

// Events a Team's channel can hear.
const (
	SlackEventAlertCritical = "alert_critical"
	SlackEventAlertWarning  = "alert_warning"
	SlackEventBackupFailed  = "backup_failed"
	SlackEventRestoreFailed = "restore_failed"
	SlackEventStoppedReport = "stopped_reporting"
)

// slackMappingDetailPattern is the activity detail of a mapping: Team, channel.
const slackMappingDetailPattern = "%s: #%s"

// slackEvents are every event a mapping can carry, in the order the page lists
// them.
//
// Failed restores are left out until an environment reports them, so neither
// the page nor a mapping offers an event that can never fire.
var slackEvents = []string{
	SlackEventAlertCritical, SlackEventAlertWarning, SlackEventBackupFailed, SlackEventStoppedReport,
}

// slackDefaultEvents are what a new mapping starts with: everything but
// warnings, which are opt-in.
var slackDefaultEvents = []string{
	SlackEventAlertCritical, SlackEventBackupFailed, SlackEventStoppedReport,
}

// SlackChannel is a channel the app can post to.
type SlackChannel struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Private bool   `json:"private,omitempty"`
}

// SlackTeamMapping is one Team and the channel it is mapped to, if any.
type SlackTeamMapping struct {
	TeamID      uint     `json:"teamId"`
	TeamName    string   `json:"teamName"`
	ChannelID   string   `json:"channelId,omitempty"`
	ChannelName string   `json:"channelName,omitempty"`
	Private     bool     `json:"private,omitempty"`
	Events      []string `json:"events,omitempty"`
}

// SlackMappings is what the mapping section of the Slack connection page reads.
type SlackMappings struct {
	Events        []string           `json:"events"`
	DefaultEvents []string           `json:"defaultEvents"`
	Teams         []SlackTeamMapping `json:"teams"`
}

// SlackMapInput maps one Team to a channel.
type SlackMapInput struct {
	TeamID    uint
	ChannelID string
	Events    []string
	// ConfirmShared says the admin accepted that members of the channel will
	// see more than one Team's alerts.
	ConfirmShared bool
}

// manage returns the admin's scope when the Organization has a connection.
func (c *SlackConnection) manage(ctx context.Context) (auth.Scope, error) {
	if !c.configured() || c.teams == nil {
		return auth.Scope{}, ErrSlackUnavailable
	}
	scope, ok := auth.ScopeFromContext(ctx)
	if !ok || !scope.Admin() {
		return auth.Scope{}, ErrSlackForbidden
	}
	if _, err := c.workspaces.OrganizationWorkspace(ctx, scope.OrganizationID); err != nil {
		if errors.Is(err, store.ErrSlackWorkspaceUnknown) {
			return auth.Scope{}, ErrSlackNotConnected
		}

		return auth.Scope{}, fmt.Errorf("read the Slack connection: %w", err)
	}

	return scope, nil
}

// Channels lists the public and private channels the app was invited to.
func (c *SlackConnection) Channels(ctx context.Context) ([]SlackChannel, error) {
	scope, err := c.manage(ctx)
	if err != nil {
		return nil, err
	}

	return c.invitedChannels(ctx, scope.OrganizationID)
}

func (c *SlackConnection) invitedChannels(ctx context.Context, organization uint) ([]SlackChannel, error) {
	token, err := c.AccessToken(ctx, organization)
	if err != nil {
		return nil, err
	}

	listed, err := c.api.Channels(ctx, token)
	if err != nil {
		c.logger.WarnContext(ctx, "slack would not list its channels", "err", err)

		return nil, ErrSlackChannels
	}

	out := make([]SlackChannel, 0, len(listed))
	for _, channel := range listed {
		out = append(out, SlackChannel{ID: channel.ID, Name: channel.Name, Private: channel.Private})
	}

	return out, nil
}

// Mappings lists every Team of the Organization with its channel, and the
// events a mapping can carry.
func (c *SlackConnection) Mappings(ctx context.Context) (SlackMappings, error) {
	scope, err := c.manage(ctx)
	if err != nil {
		return SlackMappings{}, err
	}

	teams, err := c.teams.Teams(ctx, scope.OrganizationID)
	if err != nil {
		return SlackMappings{}, fmt.Errorf("list the teams: %w", err)
	}
	mapped, err := c.workspaces.Mappings(ctx, scope.OrganizationID)
	if err != nil {
		return SlackMappings{}, err
	}

	out := SlackMappings{Events: slices.Clone(slackEvents), DefaultEvents: slices.Clone(slackDefaultEvents), Teams: make([]SlackTeamMapping, 0, len(teams))}
	for _, team := range teams {
		row := SlackTeamMapping{TeamID: team.ID, TeamName: team.Name}
		if i := slices.IndexFunc(mapped, func(m store.ChannelMapping) bool { return m.TeamID == team.ID }); i >= 0 {
			row.ChannelID, row.ChannelName, row.Events = mapped[i].ChannelRef, mapped[i].ChannelName, mapped[i].EventTypes
			row.Private = mapped[i].Private
		}
		out.Teams = append(out.Teams, row)
	}

	return out, nil
}

// MapTeam sends a Team's chosen events to a channel the app is in, replacing
// the Team's earlier channel. A channel another Team already uses is refused
// until the admin confirms sharing it.
func (c *SlackConnection) MapTeam(ctx context.Context, in SlackMapInput) error {
	scope, err := c.manage(ctx)
	if err != nil {
		return err
	}

	if len(in.Events) == 0 {
		return ErrSlackEvents
	}
	for _, event := range in.Events {
		if event == SlackEventRestoreFailed {
			return ErrSlackRestoreEvent
		}
		if !slices.Contains(slackEvents, event) {
			return ErrSlackEvents
		}
	}

	teams, err := c.teams.Teams(ctx, scope.OrganizationID)
	if err != nil {
		return fmt.Errorf("list the teams: %w", err)
	}
	i := slices.IndexFunc(teams, func(t store.Team) bool { return t.ID == in.TeamID })
	if i < 0 {
		return ErrSlackTeamUnknown
	}

	channels, err := c.invitedChannels(ctx, scope.OrganizationID)
	if err != nil {
		return err
	}
	j := slices.IndexFunc(channels, func(ch SlackChannel) bool { return ch.ID == in.ChannelID })
	if j < 0 {
		return ErrSlackChannelNotInvited
	}

	mapped, err := c.workspaces.Mappings(ctx, scope.OrganizationID)
	if err != nil {
		return err
	}
	shared := slices.ContainsFunc(mapped, func(m store.ChannelMapping) bool {
		return m.ChannelRef == in.ChannelID && m.TeamID != in.TeamID
	})
	if shared && !in.ConfirmShared {
		return ErrSlackChannelShared
	}

	events := make([]string, 0, len(in.Events))
	for _, event := range slackEvents {
		if slices.Contains(in.Events, event) {
			events = append(events, event)
		}
	}
	_, err = c.workspaces.SaveMapping(ctx, store.ChannelMapping{
		OrganizationID: scope.OrganizationID, TeamID: in.TeamID,
		ChannelRef: channels[j].ID, ChannelName: channels[j].Name, Private: channels[j].Private, EventTypes: events,
	})
	if err != nil {
		return err
	}

	c.record(ctx, "", ActionSlackChannelMap, OutcomeSucceeded, fmt.Sprintf(slackMappingDetailPattern, teams[i].Name, channels[j].Name))

	return nil
}

// UnmapTeam stops a Team's notifications going to its channel.
func (c *SlackConnection) UnmapTeam(ctx context.Context, team uint) error {
	scope, err := c.manage(ctx)
	if err != nil {
		return err
	}

	removed, err := c.workspaces.DeleteMapping(ctx, scope.OrganizationID, team)
	if err != nil {
		if errors.Is(err, store.ErrMappingUnknown) {
			return ErrSlackNotMapped
		}

		return err
	}

	name := fmt.Sprint(team)
	if teams, err := c.teams.Teams(ctx, scope.OrganizationID); err == nil {
		if i := slices.IndexFunc(teams, func(t store.Team) bool { return t.ID == team }); i >= 0 {
			name = teams[i].Name
		}
	}
	c.record(ctx, "", ActionSlackChannelUnmap, OutcomeSucceeded, fmt.Sprintf(slackMappingDetailPattern, name, removed.ChannelName))

	return nil
}
