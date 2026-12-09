package store

import (
	"context"
	"fmt"
	"time"

	"gorm.io/gorm"
)

// SixtaSchedule answers the questions the daily Sixta digest asks of the
// control plane's database. It is the one reader that looks across Teams, and
// only to learn which Teams to act for: every other method names its Team.
type SixtaSchedule struct {
	// open returns the database, or ErrNotConnected while the adapter's
	// connection has not landed.
	open func(context.Context) (*gorm.DB, error)
}

// SixtaSchedule returns the Sixta schedule's reader.
func (s *Store) SixtaSchedule() *SixtaSchedule {
	return &SixtaSchedule{open: func(ctx context.Context) (*gorm.DB, error) { return s.db.WithContext(ctx), nil }}
}

// SixtaSchedule returns the Sixta schedule's reader, resolved on each call, so
// it can be wired before the database connects.
func (s *Starter) SixtaSchedule() *SixtaSchedule {
	return &SixtaSchedule{open: func(ctx context.Context) (*gorm.DB, error) {
		db := s.Store()
		if db == nil {
			return nil, ErrNotConnected
		}

		return db.db.WithContext(ctx), nil
	}}
}

// SixtaSchedule returns the Sixta schedule's reader. It is not scoped to a Team.
func (l *Lazy) SixtaSchedule() *SixtaSchedule {
	if l == nil || l.starter == nil {
		return &SixtaSchedule{open: func(context.Context) (*gorm.DB, error) { return nil, ErrNotConnected }}
	}

	return l.starter.SixtaSchedule()
}

// EnabledTeams lists the Teams of every Organization whose Sixta connection is
// enabled, oldest first. A paused or disabled connection has none, and neither
// does an Organization that never connected.
func (s *SixtaSchedule) EnabledTeams(ctx context.Context) ([]uint, error) {
	db, err := s.open(ctx)
	if err != nil {
		return nil, err
	}

	var ids []uint
	err = db.Model(&Team{}).
		Joins("JOIN hub_sixta_connections c ON c.organization_id = hub_teams.organization_id").
		Where("c.state = ?", SixtaEnabled).
		Order("hub_teams.id").
		Pluck("hub_teams.id", &ids).Error
	if err != nil {
		return nil, fmt.Errorf("list the teams with sixta enabled: %w", scrub(err))
	}

	return ids, nil
}

// Regions maps each managed environment of the Team to its AWS region.
func (s *SixtaSchedule) Regions(ctx context.Context, team uint) (map[string]string, error) {
	db, err := s.open(ctx)
	if err != nil {
		return nil, err
	}

	var rows []ManagedEnvironment
	if err := db.Select("name", "region").Where("team_id = ?", team).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("read the regions of managed environments: %w", scrub(err))
	}

	out := make(map[string]string, len(rows))
	for _, row := range rows {
		out[row.Name] = row.Region
	}

	return out, nil
}

// ReadTimes maps each database of the Team to when its latest read of the kind
// was made.
func (s *SixtaSchedule) ReadTimes(ctx context.Context, team uint, kind string) (map[string]time.Time, error) {
	db, err := s.open(ctx)
	if err != nil {
		return nil, err
	}

	var rows []SixtaRead
	if err := db.Select("database_id", "read_at").Where("team_id = ? AND kind = ?", team, kind).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("read when sixta last read each database: %w", scrub(err))
	}

	out := make(map[string]time.Time, len(rows))
	for _, row := range rows {
		out[row.DatabaseID] = row.ReadAt
	}

	return out, nil
}
