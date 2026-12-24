package store

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// States of an Organization's Sixta connection. An Organization with no row is
// not connected, which is not a state a row can hold.
const (
	SixtaEnabled  = "enabled"
	SixtaPaused   = "paused"
	SixtaDisabled = "disabled"
)

// Where an Organization's Sixta token came from.
const (
	// SixtaSourcePartner means the control plane created the Sixta organization
	// through the partner API.
	SixtaSourcePartner = "partner"
	// SixtaSourcePasted means an admin pasted a token from Sixta.
	SixtaSourcePasted = "pasted"
)

// What the Sixta store can refuse.
var (
	// ErrSixtaNotConnected means the Organization has no connection, or one with
	// no token left to use.
	ErrSixtaNotConnected = errors.New("the organization has no sixta connection")
	// ErrSixtaConnected means the Organization already has an enabled or paused
	// connection and the write did not ask to replace it.
	ErrSixtaConnected = errors.New("the organization is already connected to sixta")
	// ErrSixtaState means the connection is not in a state the change starts from.
	ErrSixtaState = errors.New("the sixta connection is not in a state that allows that")
)

// SixtaConnection is one Organization's connection to Sixta. The token is
// sealed: the control plane replays it to Sixta Connect, so it has to be read
// back, and a database dump on its own does not yield a usable token.
type SixtaConnection struct {
	OrganizationID uint   `gorm:"primaryKey"`
	State          string `gorm:"size:16;not null"`
	Source         string `gorm:"size:16;not null"`
	// SixtaOrganizationID names the organization in Sixta's partner API. It is
	// empty for a pasted token.
	SixtaOrganizationID string `gorm:"column:sixta_organization_id;size:200;not null;default:''"`
	// Sealed is the Organization token. It is empty once the connection is
	// disabled: Sixta no longer accepts the token.
	Sealed string `gorm:"type:text;not null;default:''"`
	// EnabledBy is the name the console showed for the person who connected it.
	EnabledBy string    `gorm:"size:200;not null;default:''"`
	EnabledAt time.Time `gorm:"not null"`
	// The allowance is the latest one Sixta reported. AllowanceAt is nil until
	// it has reported one.
	AllowanceUsed     int `gorm:"not null;default:0"`
	AllowanceLimit    int `gorm:"not null;default:0"`
	AllowanceResetsAt *time.Time
	AllowanceTalkURL  string `gorm:"column:allowance_talk_url;type:text;not null;default:''"`
	AllowanceAt       *time.Time
	UpdatedAt         time.Time `gorm:"not null"`
}

// TableName pins the table name.
func (SixtaConnection) TableName() string { return "hub_sixta_connections" }

// SixtaConnect is a connection to write. Token is the plain Organization
// token, sealed on the way in.
type SixtaConnect struct {
	OrganizationID      uint
	Source              string
	SixtaOrganizationID string
	Token               string
	EnabledBy           string
	Now                 time.Time
	// Replace lets the write take over an enabled or paused connection, as a
	// paste over an earlier paste does. Without it such a connection is refused.
	Replace bool
}

// SixtaAllowance is what Sixta reported about the Organization's monthly reads.
type SixtaAllowance struct {
	Used           int
	Limit          int
	ResetsAt       time.Time
	TalkToSixtaURL string
}

// Sixta is the store of Sixta connections, one row per Organization.
type Sixta struct {
	// open returns the database, or ErrNotConnected while the adapter's
	// connection has not landed.
	open   func(context.Context) (*gorm.DB, error)
	cipher *Cipher
}

// Sixta returns the Sixta connection state. cipher seals the token.
func (s *Store) Sixta(cipher *Cipher) *Sixta {
	return &Sixta{open: func(ctx context.Context) (*gorm.DB, error) { return s.db.WithContext(ctx), nil }, cipher: cipher}
}

// Sixta returns the Sixta connection state, resolved on each call, so it can
// be wired before the database connects.
func (s *Starter) Sixta(cipher *Cipher) *Sixta {
	return &Sixta{open: func(ctx context.Context) (*gorm.DB, error) {
		db := s.Store()
		if db == nil {
			return nil, ErrNotConnected
		}

		return db.db.WithContext(ctx), nil
	}, cipher: cipher}
}

// Sixta returns the Sixta connection state. It is per Organization, so the
// Team this state was scoped to plays no part.
func (l *Lazy) Sixta() *Sixta {
	if l == nil || l.starter == nil {
		return &Sixta{open: func(context.Context) (*gorm.DB, error) { return nil, ErrNotConnected }}
	}

	return l.starter.Sixta(l.cipher)
}

func sixtaBinding(organization uint) string {
	return "hub_sixta_connections\x1f" + strconv.FormatUint(uint64(organization), 10)
}

// Get returns the Organization's connection with its token still sealed.
func (s *Sixta) Get(ctx context.Context, organization uint) (SixtaConnection, error) {
	db, err := s.open(ctx)
	if err != nil {
		return SixtaConnection{}, err
	}

	var row SixtaConnection
	err = db.Where("organization_id = ?", organization).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return SixtaConnection{}, ErrSixtaNotConnected
	}
	if err != nil {
		return SixtaConnection{}, fmt.Errorf("read sixta connection: %w", scrub(err))
	}

	return row, nil
}

// Token returns the Organization token, opened. A connection whose token was
// dropped when it was disabled reads as not connected.
func (s *Sixta) Token(ctx context.Context, organization uint) (string, error) {
	row, err := s.Get(ctx, organization)
	if err != nil {
		return "", err
	}
	if row.Sealed == "" {
		return "", ErrSixtaNotConnected
	}

	token, err := s.cipher.Open(sixtaBinding(organization), row.Sealed)
	if err != nil {
		return "", fmt.Errorf("read the sixta token: %w", err)
	}

	return token, nil
}

// Connect stores an enabled connection. It starts the Organization's row, or
// starts it again after a disable, and clears the allowance of the one before.
// An enabled or paused connection is refused unless the write replaces it, and
// the check and the write are one transaction, so two clicks make one
// connection.
func (s *Sixta) Connect(ctx context.Context, in SixtaConnect) error {
	db, err := s.open(ctx)
	if err != nil {
		return err
	}

	sealed, err := s.seal(in.OrganizationID, in.Token)
	if err != nil {
		return err
	}

	now := in.Now.UTC()
	row := SixtaConnection{
		OrganizationID: in.OrganizationID, State: SixtaEnabled, Source: in.Source,
		SixtaOrganizationID: in.SixtaOrganizationID, Sealed: sealed, EnabledBy: in.EnabledBy,
		EnabledAt: now, UpdatedAt: now,
	}

	err = db.Transaction(func(tx *gorm.DB) error {
		// The insert settles who is first: a second writer waits on the unique
		// key, inserts nothing, and then finds the first one's row.
		inserted := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row)
		if inserted.Error != nil || inserted.RowsAffected > 0 {
			return inserted.Error
		}

		var current SixtaConnection
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("organization_id = ?", in.OrganizationID).Take(&current).Error; err != nil {
			return err
		}
		if !in.Replace && (current.State == SixtaEnabled || current.State == SixtaPaused) {
			return ErrSixtaConnected
		}

		return tx.Model(&SixtaConnection{}).Where("organization_id = ?", in.OrganizationID).
			Select("*").Omit("organization_id").Updates(&row).Error
	})
	if errors.Is(err, ErrSixtaConnected) {
		return err
	}
	if err != nil {
		return fmt.Errorf("save sixta connection: %w", scrub(err))
	}

	return nil
}

// Transition moves the connection to a state, when it is in one of from.
// Disabling drops the token, which Sixta no longer accepts.
func (s *Sixta) Transition(ctx context.Context, organization uint, from []string, to string, now time.Time) error {
	db, err := s.open(ctx)
	if err != nil {
		return err
	}

	changes := map[string]any{"state": to, "updated_at": now.UTC()}
	if to == SixtaDisabled {
		changes["sealed"] = ""
	}

	result := db.Model(&SixtaConnection{}).
		Where("organization_id = ? AND state IN ?", organization, from).Updates(changes)
	if result.Error != nil {
		return fmt.Errorf("move sixta connection: %w", scrub(result.Error))
	}
	if result.RowsAffected > 0 {
		return nil
	}

	if _, err := s.Get(ctx, organization); err != nil {
		return err
	}

	return ErrSixtaState
}

// SaveAllowance keeps the allowance Sixta last reported.
func (s *Sixta) SaveAllowance(ctx context.Context, organization uint, a SixtaAllowance, now time.Time) error {
	db, err := s.open(ctx)
	if err != nil {
		return err
	}

	at := now.UTC()
	changes := map[string]any{
		"allowance_used": a.Used, "allowance_limit": a.Limit, "allowance_talk_url": a.TalkToSixtaURL,
		"allowance_at": &at, "updated_at": at,
	}
	if a.ResetsAt.IsZero() {
		changes["allowance_resets_at"] = nil
	} else {
		resets := a.ResetsAt.UTC()
		changes["allowance_resets_at"] = &resets
	}

	result := db.Model(&SixtaConnection{}).Where("organization_id = ?", organization).Updates(changes)
	if result.Error != nil {
		return fmt.Errorf("save sixta allowance: %w", scrub(result.Error))
	}
	if result.RowsAffected == 0 {
		return ErrSixtaNotConnected
	}

	return nil
}

// Remove deletes the Organization's connection. One that is not there is
// removed already.
func (s *Sixta) Remove(ctx context.Context, organization uint) error {
	db, err := s.open(ctx)
	if err != nil {
		return err
	}

	if err := db.Where("organization_id = ?", organization).Delete(&SixtaConnection{}).Error; err != nil {
		return fmt.Errorf("remove sixta connection: %w", scrub(err))
	}

	return nil
}

func (s *Sixta) seal(organization uint, token string) (string, error) {
	if s.cipher == nil {
		return "", errors.New("no encryption key is configured, so this value cannot be stored")
	}

	sealed, err := s.cipher.Seal(sixtaBinding(organization), token)
	if err != nil {
		return "", fmt.Errorf("seal the sixta token: %w", err)
	}

	return sealed, nil
}
