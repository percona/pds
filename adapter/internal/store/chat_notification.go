package store

import (
	"context"
	"fmt"
	"time"

	"gorm.io/gorm"
)

// What a notification is about.
const (
	// NotificationAlert is a firing alert, one per fingerprint.
	NotificationAlert = "alert"
	// NotificationRestore is a failed restore. It is posted once.
	NotificationRestore = "restore"
	// NotificationReporting is an environment that stopped reporting.
	NotificationReporting = "reporting"
)

// States a notification is in.
const (
	NotificationFiring   = "firing"
	NotificationResolved = "resolved"
	// NotificationSent is for an event with no end, such as a failed restore.
	NotificationSent = "sent"
)

// ChatNotification is the message a Chat platform holds for one event of one
// Team, so the notifier posts it once, edits it as the event ends, and does not
// post it again after a restart. The channel and message references are opaque
// to the store. It carries what the message is rebuilt from: the edit that
// resolves it needs the same facts as the post that opened it.
type ChatNotification struct {
	ID             uint   `gorm:"primaryKey;autoIncrement"`
	OrganizationID uint   `gorm:"not null;index"`
	TeamID         uint   `gorm:"not null;uniqueIndex:uidx_chat_notifications_event,priority:1"`
	Kind           string `gorm:"size:16;not null;uniqueIndex:uidx_chat_notifications_event,priority:2"`
	// Fingerprint names the event inside the Team: the alert's id, the failed
	// restore's id, or the environment that stopped reporting.
	Fingerprint string `gorm:"size:255;not null;uniqueIndex:uidx_chat_notifications_event,priority:3"`
	Platform    string `gorm:"size:16;not null"`
	Environment string `gorm:"size:128;not null"`
	ChannelRef  string `gorm:"size:64;not null"`
	MessageRef  string `gorm:"size:64;not null"`
	State       string `gorm:"size:16;not null"`
	// BurstGroup is the same for every alert held in one grouped message, and
	// empty for an alert with a message of its own.
	BurstGroup string `gorm:"size:192;not null;default:''"`
	Rule       string `gorm:"size:64;not null;default:''"`
	Severity   string `gorm:"size:16;not null;default:''"`
	Title      string `gorm:"size:255;not null;default:''"`
	Summary    string `gorm:"type:text;not null;default:''"`
	Database   string `gorm:"size:255;not null;default:''"`
	// ActionLabel and ActionPath are the console's action for the alert. The
	// path is relative: the link is built from the public address when sent.
	ActionLabel string     `gorm:"size:64;not null;default:''"`
	ActionPath  string     `gorm:"size:512;not null;default:''"`
	StartedAt   time.Time  `gorm:"not null"`
	ResolvedAt  *time.Time `gorm:""`
	CreatedAt   time.Time  `gorm:"not null"`
	UpdatedAt   time.Time  `gorm:"not null"`
}

// TableName pins the table name.
func (ChatNotification) TableName() string { return "chat_notifications" }

// ChatNotifications is the store of the notifier's messages.
type ChatNotifications struct {
	open func(context.Context) (*gorm.DB, error)
}

// Notifications returns the notification records.
func (s *Store) Notifications() *ChatNotifications {
	return &ChatNotifications{open: func(ctx context.Context) (*gorm.DB, error) { return s.db.WithContext(ctx), nil }}
}

// Notifications returns the notification records, resolved on each call so it
// can be wired before the database connects.
func (s *Starter) Notifications() *ChatNotifications {
	return &ChatNotifications{open: func(ctx context.Context) (*gorm.DB, error) {
		db := s.Store()
		if db == nil {
			return nil, ErrNotConnected
		}

		return db.db.WithContext(ctx), nil
	}}
}

// ForTeam lists a Team's notifications.
func (n *ChatNotifications) ForTeam(ctx context.Context, team uint) ([]ChatNotification, error) {
	db, err := n.open(ctx)
	if err != nil {
		return nil, err
	}

	var rows []ChatNotification
	if err := db.Where("team_id = ?", team).Order("id").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("read the notifications: %w", scrub(err))
	}

	return rows, nil
}

// Save creates a notification, or updates the one it names by id. A second
// notification for the same event of a Team is refused.
func (n *ChatNotifications) Save(ctx context.Context, notification ChatNotification) (ChatNotification, error) {
	db, err := n.open(ctx)
	if err != nil {
		return ChatNotification{}, err
	}

	notification.Platform = PlatformSlack
	now := time.Now().UTC()
	notification.UpdatedAt = now
	if notification.ID == 0 {
		notification.CreatedAt = now
		err = db.Create(&notification).Error
	} else {
		err = db.Save(&notification).Error
	}
	if err != nil {
		return ChatNotification{}, fmt.Errorf("save the notification: %w", scrub(err))
	}

	return notification, nil
}
