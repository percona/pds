package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ErrSixtaReadNotFound means the Team has no stored read of that database and
// kind.
var ErrSixtaReadNotFound = errors.New("there is no stored sixta read of that database")

// SixtaRead is the latest read of one database for one event kind (health,
// digest or alert): what Sixta found, and when each finding was first seen. The
// next read of the same kind replaces the row, and the row goes with its
// database. Nothing the agent collected is kept here, only what Sixta answered.
type SixtaRead struct {
	TeamID uint `gorm:"primaryKey"`
	// DatabaseID is environment/namespace.name.
	DatabaseID string `gorm:"primaryKey;size:600"`
	Kind       string `gorm:"primaryKey;size:16"`
	// OrganizationID is the Organization the Team belonged to when the read was
	// made. It is what Disable and a deleted Organization delete by.
	OrganizationID uint      `gorm:"not null;index"`
	Engine         string    `gorm:"size:32;not null;default:''"`
	Severity       string    `gorm:"size:32;not null;default:''"`
	FindingCount   int       `gorm:"not null;default:0"`
	ReadAt         time.Time `gorm:"not null"`
	Report         string    `gorm:"type:text;not null;default:''"`
	// Findings is a JSON array and FirstSeen a JSON object of finding id to the
	// time the finding first appeared in a read of this kind. The service reads
	// and writes both.
	Findings  string `gorm:"type:jsonb;not null"`
	FirstSeen string `gorm:"type:jsonb;not null"`
	// WithoutSynthesis means Sixta had no full reads left, so the report is the
	// findings alone. ResumesAt and TalkToSixtaURL come with that answer.
	WithoutSynthesis bool `gorm:"not null;default:false"`
	ResumesAt        *time.Time
	TalkToSixtaURL   string    `gorm:"column:talk_to_sixta_url;type:text;not null;default:''"`
	UpdatedAt        time.Time `gorm:"not null"`
}

// TableName pins the table name.
func (SixtaRead) TableName() string { return "hub_sixta_reads" }

// SixtaReads is the store of Sixta reads. Reads are scoped by Team: the Team
// that owns the database is the only one that reads them.
type SixtaReads struct {
	// open returns the database, or ErrNotConnected while the adapter's
	// connection has not landed.
	open func(context.Context) (*gorm.DB, error)
}

// SixtaReads returns the Sixta read store.
func (s *Store) SixtaReads() *SixtaReads {
	return &SixtaReads{open: func(ctx context.Context) (*gorm.DB, error) { return s.db.WithContext(ctx), nil }}
}

// SixtaReads returns the Sixta read store, resolved on each call, so it can be
// wired before the database connects.
func (s *Starter) SixtaReads() *SixtaReads {
	return &SixtaReads{open: func(ctx context.Context) (*gorm.DB, error) {
		db := s.Store()
		if db == nil {
			return nil, ErrNotConnected
		}

		return db.db.WithContext(ctx), nil
	}}
}

// SixtaReads returns the Sixta read store. Every method names its Team, so the
// Team this state was scoped to plays no part.
func (l *Lazy) SixtaReads() *SixtaReads {
	if l == nil || l.starter == nil {
		return &SixtaReads{open: func(context.Context) (*gorm.DB, error) { return nil, ErrNotConnected }}
	}

	return l.starter.SixtaReads()
}

// Save stores a read, replacing the Team's earlier read of the same database and
// kind.
func (s *SixtaReads) Save(ctx context.Context, row SixtaRead) error {
	db, err := s.open(ctx)
	if err != nil {
		return err
	}

	row.UpdatedAt = time.Now().UTC()
	err = db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "team_id"}, {Name: "database_id"}, {Name: "kind"}},
		UpdateAll: true,
	}).Create(&row).Error
	if err != nil {
		return fmt.Errorf("save sixta read: %w", scrub(err))
	}

	return nil
}

// Get returns the Team's read of a database for one kind.
func (s *SixtaReads) Get(ctx context.Context, team uint, databaseID, kind string) (SixtaRead, error) {
	db, err := s.open(ctx)
	if err != nil {
		return SixtaRead{}, err
	}

	var row SixtaRead
	err = db.Where("team_id = ? AND database_id = ? AND kind = ?", team, databaseID, kind).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return SixtaRead{}, ErrSixtaReadNotFound
	}
	if err != nil {
		return SixtaRead{}, fmt.Errorf("read sixta read: %w", scrub(err))
	}

	return row, nil
}

// List returns every stored read of a database the Team owns, one for each kind.
func (s *SixtaReads) List(ctx context.Context, team uint, databaseID string) ([]SixtaRead, error) {
	db, err := s.open(ctx)
	if err != nil {
		return nil, err
	}

	var rows []SixtaRead
	err = db.Where("team_id = ? AND database_id = ?", team, databaseID).Order("kind").Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("list sixta reads: %w", scrub(err))
	}

	return rows, nil
}

// DeleteDatabases deletes the Team's reads of the databases.
func (s *SixtaReads) DeleteDatabases(ctx context.Context, team uint, databaseIDs []string) error {
	if len(databaseIDs) == 0 {
		return nil
	}

	db, err := s.open(ctx)
	if err != nil {
		return err
	}

	if err := db.Where("team_id = ? AND database_id IN ?", team, databaseIDs).Delete(&SixtaRead{}).Error; err != nil {
		return fmt.Errorf("delete sixta reads of databases: %w", scrub(err))
	}

	return nil
}

// DeleteOrganization deletes every read made for the Organization, in all of its
// Teams.
func (s *SixtaReads) DeleteOrganization(ctx context.Context, organization uint) error {
	db, err := s.open(ctx)
	if err != nil {
		return err
	}

	if err := db.Where("organization_id = ?", organization).Delete(&SixtaRead{}).Error; err != nil {
		return fmt.Errorf("delete sixta reads of an organization: %w", scrub(err))
	}

	return nil
}

// TeamOrganization returns the Organization a Team belongs to.
func (s *SixtaReads) TeamOrganization(ctx context.Context, team uint) (uint, error) {
	db, err := s.open(ctx)
	if err != nil {
		return 0, err
	}

	var row Team
	if err := db.Select("organization_id").Take(&row, team).Error; err != nil {
		return 0, fmt.Errorf("read the team's organization: %w", scrub(err))
	}

	return row.OrganizationID, nil
}
