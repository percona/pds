package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Errors the Slack lookup distinguishes.
var (
	// ErrSlackWorkspaceUnknown means no Organization has this workspace.
	ErrSlackWorkspaceUnknown = errors.New("no organization is connected to that Slack workspace")
	// ErrSlackWorkspaceTaken means another Organization holds the workspace.
	ErrSlackWorkspaceTaken = errors.New("that Slack workspace is connected to another organization")
	// ErrSlackOrganizationConnected means the Organization already holds a
	// different workspace.
	ErrSlackOrganizationConnected = errors.New("the organization is connected to another Slack workspace")
	// ErrSlackStateUnknown means the install state was never issued, is spent,
	// or has expired. The three read the same on purpose.
	ErrSlackStateUnknown = errors.New("that Slack install state is not valid")
	// ErrMappingUnknown means the Team has no channel mapping.
	ErrMappingUnknown = errors.New("the team has no channel mapping")
)

// PlatformSlack is the Chat platform the first channel mappings belong to.
const PlatformSlack = "slack"

// SlackWorkspace routes a Slack workspace to the Organization that installed
// the app in it. It holds no secret, so an inbound event can be placed before
// any sealed value is opened. An Organization holds one workspace.
type SlackWorkspace struct {
	WorkspaceID    string    `gorm:"primaryKey;size:32"`
	OrganizationID uint      `gorm:"not null;uniqueIndex"`
	CreatedAt      time.Time `gorm:"not null"`
}

// TableName pins the table name.
func (SlackWorkspace) TableName() string { return "slack_workspaces" }

// SlackInstallState is one Add to Slack attempt. Only the hash of the state
// is kept, so a read of this table hands nobody a working callback. It binds
// the attempt to the admin's session and Organization.
type SlackInstallState struct {
	Hash           string    `gorm:"primaryKey;size:64"`
	SessionHash    string    `gorm:"size:64;not null"`
	UserID         uint      `gorm:"not null"`
	OrganizationID uint      `gorm:"not null"`
	ExpiresAt      time.Time `gorm:"not null;index"`
}

// TableName pins the table name.
func (SlackInstallState) TableName() string { return "slack_install_states" }

// ChannelMapping sends a Team's notifications to one channel of a Chat
// platform. The channel reference is opaque to the store. A Team has at most
// one mapping, and EventTypes lists the events that go there.
type ChannelMapping struct {
	ID             uint      `gorm:"primaryKey;autoIncrement"`
	OrganizationID uint      `gorm:"not null;index"`
	Platform       string    `gorm:"size:16;not null"`
	TeamID         uint      `gorm:"not null;uniqueIndex"`
	ChannelRef     string    `gorm:"size:64;not null"`
	ChannelName    string    `gorm:"size:128;not null"`
	Private        bool      `gorm:"not null;default:false"`
	EventTypes     []string  `gorm:"type:jsonb;serializer:json;not null"`
	CreatedAt      time.Time `gorm:"not null"`
	UpdatedAt      time.Time `gorm:"not null"`
}

// TableName pins the table name.
func (ChannelMapping) TableName() string { return "chat_channel_mappings" }

// SlackWorkspaces is the store of the workspace lookup and install states.
type SlackWorkspaces struct {
	// open returns the database, or ErrNotConnected while the adapter's
	// connection has not landed.
	open func(context.Context) (*gorm.DB, error)
}

// Slack returns the Slack workspace lookup.
func (s *Store) Slack() *SlackWorkspaces {
	return &SlackWorkspaces{open: func(ctx context.Context) (*gorm.DB, error) { return s.db.WithContext(ctx), nil }}
}

// Slack returns the Slack workspace lookup, resolved on each call so it can be
// wired before the database connects.
func (s *Starter) Slack() *SlackWorkspaces {
	return &SlackWorkspaces{open: func(ctx context.Context) (*gorm.DB, error) {
		db := s.Store()
		if db == nil {
			return nil, ErrNotConnected
		}

		return db.db.WithContext(ctx), nil
	}}
}

// ClaimWorkspace routes a workspace to an Organization. The same Organization
// claiming it again is a no-op, another Organization is refused, and an
// Organization that holds a different workspace must release it first.
func (w *SlackWorkspaces) ClaimWorkspace(ctx context.Context, workspaceID string, organization uint) error {
	db, err := w.open(ctx)
	if err != nil {
		return err
	}

	err = db.Transaction(func(tx *gorm.DB) error {
		row := SlackWorkspace{WorkspaceID: workspaceID, OrganizationID: organization, CreatedAt: time.Now().UTC()}
		insert := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "workspace_id"}}, DoNothing: true}).Create(&row)
		if insert.Error != nil {
			return insert.Error
		}
		if insert.RowsAffected == 1 {
			return nil
		}

		var held SlackWorkspace
		if err := tx.Take(&held, "workspace_id = ?", workspaceID).Error; err != nil {
			return err
		}
		if held.OrganizationID != organization {
			return ErrSlackWorkspaceTaken
		}

		return nil
	})
	if err != nil {
		if errors.Is(err, ErrSlackWorkspaceTaken) {
			return err
		}
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			return ErrSlackOrganizationConnected
		}

		return fmt.Errorf("claim the Slack workspace: %w", scrub(err))
	}

	return nil
}

// WorkspaceOrganization returns the Organization a workspace belongs to.
func (w *SlackWorkspaces) WorkspaceOrganization(ctx context.Context, workspaceID string) (uint, error) {
	db, err := w.open(ctx)
	if err != nil {
		return 0, err
	}

	var row SlackWorkspace
	if err := db.Take(&row, "workspace_id = ?", workspaceID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return 0, ErrSlackWorkspaceUnknown
		}

		return 0, fmt.Errorf("read the Slack workspace: %w", scrub(err))
	}

	return row.OrganizationID, nil
}

// OrganizationWorkspace returns the workspace an Organization holds.
func (w *SlackWorkspaces) OrganizationWorkspace(ctx context.Context, organization uint) (string, error) {
	db, err := w.open(ctx)
	if err != nil {
		return "", err
	}

	var row SlackWorkspace
	if err := db.Take(&row, "organization_id = ?", organization).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", ErrSlackWorkspaceUnknown
		}

		return "", fmt.Errorf("read the Slack workspace: %w", scrub(err))
	}

	return row.WorkspaceID, nil
}

// ReleaseWorkspace deletes an Organization's lookup entry. Having none is not
// an error.
func (w *SlackWorkspaces) ReleaseWorkspace(ctx context.Context, organization uint) error {
	db, err := w.open(ctx)
	if err != nil {
		return err
	}

	err = db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("organization_id = ? AND platform = ?", organization, PlatformSlack).Delete(&ChannelMapping{}).Error; err != nil {
			return err
		}
		if err := tx.Where("organization_id = ? AND platform = ?", organization, PlatformSlack).Delete(&ChatNotification{}).Error; err != nil {
			return err
		}

		return tx.Where("organization_id = ?", organization).Delete(&SlackWorkspace{}).Error
	})
	if err != nil {
		return fmt.Errorf("release the Slack workspace: %w", scrub(err))
	}

	return nil
}

// SaveMapping stores a Team's channel mapping, replacing the one it had.
func (w *SlackWorkspaces) SaveMapping(ctx context.Context, mapping ChannelMapping) (ChannelMapping, error) {
	db, err := w.open(ctx)
	if err != nil {
		return ChannelMapping{}, err
	}

	mapping.Platform = PlatformSlack
	now := time.Now().UTC()
	mapping.CreatedAt, mapping.UpdatedAt = now, now
	err = db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "team_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"platform", "channel_ref", "channel_name", "private", "event_types", "updated_at"}),
	}).Create(&mapping).Error
	if err != nil {
		return ChannelMapping{}, fmt.Errorf("save the channel mapping: %w", scrub(err))
	}

	return mapping, nil
}

// Mappings lists an Organization's channel mappings, oldest first.
func (w *SlackWorkspaces) Mappings(ctx context.Context, organization uint) ([]ChannelMapping, error) {
	db, err := w.open(ctx)
	if err != nil {
		return nil, err
	}

	var rows []ChannelMapping
	if err := db.Where("organization_id = ? AND platform = ?", organization, PlatformSlack).Order("id").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("read the channel mappings: %w", scrub(err))
	}

	return rows, nil
}

// AllMappings lists every Organization's channel mappings, for the notifier,
// which serves all of them.
func (w *SlackWorkspaces) AllMappings(ctx context.Context) ([]ChannelMapping, error) {
	db, err := w.open(ctx)
	if err != nil {
		return nil, err
	}

	var rows []ChannelMapping
	if err := db.Where("platform = ?", PlatformSlack).Order("id").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("read the channel mappings: %w", scrub(err))
	}

	return rows, nil
}

// DeleteMapping removes a Team's mapping and the notifications it held, and
// returns what the mapping was.
func (w *SlackWorkspaces) DeleteMapping(ctx context.Context, organization, team uint) (ChannelMapping, error) {
	db, err := w.open(ctx)
	if err != nil {
		return ChannelMapping{}, err
	}

	var removed []ChannelMapping
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Returning{}).Where("organization_id = ? AND team_id = ?", organization, team).Delete(&removed).Error; err != nil {
			return err
		}

		return tx.Where("organization_id = ? AND team_id = ?", organization, team).Delete(&ChatNotification{}).Error
	})
	if err != nil {
		return ChannelMapping{}, fmt.Errorf("delete the channel mapping: %w", scrub(err))
	}
	if len(removed) != 1 {
		return ChannelMapping{}, ErrMappingUnknown
	}

	return removed[0], nil
}

// SaveInstallState stores one install attempt and drops the ones that expired.
func (w *SlackWorkspaces) SaveInstallState(ctx context.Context, state SlackInstallState) error {
	db, err := w.open(ctx)
	if err != nil {
		return err
	}

	err = db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("expires_at < ?", time.Now().UTC()).Delete(&SlackInstallState{}).Error; err != nil {
			return err
		}

		return tx.Create(&state).Error
	})
	if err != nil {
		return fmt.Errorf("save the Slack install state: %w", scrub(err))
	}

	return nil
}

// SpendInstallState reads and deletes one install attempt in one statement,
// so two callbacks cannot both win. An expired attempt is deleted and refused.
func (w *SlackWorkspaces) SpendInstallState(ctx context.Context, hash string, now time.Time) (SlackInstallState, error) {
	db, err := w.open(ctx)
	if err != nil {
		return SlackInstallState{}, err
	}

	var spent []SlackInstallState
	if err := db.Clauses(clause.Returning{}).Where("hash = ?", hash).Delete(&spent).Error; err != nil {
		return SlackInstallState{}, fmt.Errorf("spend the Slack install state: %w", scrub(err))
	}
	if len(spent) != 1 || !spent[0].ExpiresAt.After(now) {
		return SlackInstallState{}, ErrSlackStateUnknown
	}

	return spent[0], nil
}
