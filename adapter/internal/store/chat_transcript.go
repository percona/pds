package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ErrTranscriptNotFound means a conversation has no transcript: none was kept,
// it expired, or it was purged.
var ErrTranscriptNotFound = errors.New("chat transcript not found")

// TranscriptMessage is one turn of a transcript.
type TranscriptMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// ChatTranscript is the thread of one conversation on a chat platform, kept so
// the next message continues it. The reference is opaque to the store.
type ChatTranscript struct {
	OrganizationID uint
	Platform       string
	Ref            string
	// Account is the chat account that holds the conversation, so ending that
	// person's link removes it.
	Account string
	// TeamID is the Team the person acted in, which the content is sealed to.
	TeamID    uint
	Messages  []TranscriptMessage
	ExpiresAt time.Time
	// OpenStream names the message being streamed into this conversation, and is
	// empty when none is, so a restart can close one it left open.
	OpenStream string
	// StreamOwner is the process that is writing OpenStream, so another one
	// that restarts does not close a reply that is still being written.
	StreamOwner string
}

// OpenStream is a streamed reply a conversation left open.
type OpenStream struct {
	OrganizationID uint
	Platform       string
	Ref            string
	Stream         string
	// Owner is the process that opened it, and OpenedAt is when the transcript
	// was last saved with it open.
	Owner    string
	OpenedAt time.Time
}

// ChatTranscriptRow is a transcript as stored. The messages are sealed against
// the row, so a transcript cannot be moved to another conversation or Team and
// still open.
type ChatTranscriptRow struct {
	ID             uint      `gorm:"primaryKey;autoIncrement"`
	OrganizationID uint      `gorm:"not null;uniqueIndex:uidx_chat_transcripts_ref,priority:1;index:idx_chat_transcripts_account,priority:1"`
	Platform       string    `gorm:"size:16;not null;uniqueIndex:uidx_chat_transcripts_ref,priority:2;index:idx_chat_transcripts_account,priority:2"`
	Ref            string    `gorm:"size:128;not null;uniqueIndex:uidx_chat_transcripts_ref,priority:3"`
	Account        string    `gorm:"size:64;not null;index:idx_chat_transcripts_account,priority:3"`
	TeamID         uint      `gorm:"not null"`
	Messages       string    `gorm:"type:text;not null"`
	OpenStream     string    `gorm:"size:128;not null;default:''"`
	StreamOwner    string    `gorm:"size:64;not null;default:''"`
	ExpiresAt      time.Time `gorm:"not null;index"`
	UpdatedAt      time.Time `gorm:"not null"`
}

// TableName pins the table name.
func (ChatTranscriptRow) TableName() string { return "chat_transcripts" }

// ChatTranscripts is the store of conversation transcripts.
type ChatTranscripts struct {
	// open returns the database and the cipher that seals transcripts.
	open func(context.Context) (*gorm.DB, *Cipher, error)
}

// Transcripts returns the transcript store.
func (s *Store) Transcripts() *ChatTranscripts {
	return &ChatTranscripts{open: func(ctx context.Context) (*gorm.DB, *Cipher, error) { return s.db.WithContext(ctx), s.cipher, nil }}
}

// Transcripts returns the transcript store, resolved on each call so it can be
// wired before the database connects.
func (s *Starter) Transcripts() *ChatTranscripts {
	return &ChatTranscripts{open: func(ctx context.Context) (*gorm.DB, *Cipher, error) {
		db := s.Store()
		if db == nil {
			return nil, nil, ErrNotConnected
		}

		return db.db.WithContext(ctx), db.cipher, nil
	}}
}

func transcriptBinding(organization uint, platform, ref string, team uint) string {
	return "chat_transcripts\x1f" + strconv.FormatUint(uint64(organization), 10) + "\x1f" + platform + "\x1f" + ref +
		"\x1f" + strconv.FormatUint(uint64(team), 10)
}

// Load returns a conversation's transcript, or ErrTranscriptNotFound when none
// is kept, it expired by now, or it is not the caller's: it must belong to the
// same chat account and to the Team the caller acts in now, so a person who
// moved to another Team, or another person in the same thread, starts afresh.
func (c *ChatTranscripts) Load(ctx context.Context, organization uint, platform, ref, account string, team uint, now time.Time) (ChatTranscript, error) {
	db, cipher, err := c.open(ctx)
	if err != nil {
		return ChatTranscript{}, err
	}

	var row ChatTranscriptRow
	err = db.Where("organization_id = ? AND platform = ? AND ref = ? AND account = ? AND team_id = ? AND expires_at > ?", organization, platform, ref, account, team, now.UTC()).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ChatTranscript{}, ErrTranscriptNotFound
	}
	if err != nil {
		return ChatTranscript{}, fmt.Errorf("read the transcript: %w", scrub(err))
	}
	if cipher == nil {
		return ChatTranscript{}, errors.New("no encryption key is configured, so this value cannot be read")
	}

	raw, err := cipher.Open(transcriptBinding(organization, platform, ref, row.TeamID), row.Messages)
	if err != nil {
		return ChatTranscript{}, fmt.Errorf("read the transcript: %w", err)
	}
	var messages []TranscriptMessage
	if err := json.Unmarshal([]byte(raw), &messages); err != nil {
		return ChatTranscript{}, errors.New("read the transcript: it is not readable")
	}

	return ChatTranscript{
		OrganizationID: organization, Platform: platform, Ref: ref, Account: row.Account, TeamID: row.TeamID,
		Messages: messages, ExpiresAt: row.ExpiresAt, OpenStream: row.OpenStream, StreamOwner: row.StreamOwner,
	}, nil
}

// Save stores a transcript, replacing the one the conversation has, and drops
// every transcript that expired by now.
func (c *ChatTranscripts) Save(ctx context.Context, transcript ChatTranscript, now time.Time) error {
	db, cipher, err := c.open(ctx)
	if err != nil {
		return err
	}
	if cipher == nil {
		return errors.New("no encryption key is configured, so this value cannot be stored")
	}

	raw, err := json.Marshal(transcript.Messages)
	if err != nil {
		return fmt.Errorf("save the transcript: %w", err)
	}
	sealed, err := cipher.Seal(transcriptBinding(transcript.OrganizationID, transcript.Platform, transcript.Ref, transcript.TeamID), string(raw))
	if err != nil {
		return fmt.Errorf("save the transcript: %w", err)
	}

	err = db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("expires_at <= ?", now.UTC()).Delete(&ChatTranscriptRow{}).Error; err != nil {
			return err
		}

		return tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "organization_id"}, {Name: "platform"}, {Name: "ref"}},
			DoUpdates: clause.AssignmentColumns([]string{"account", "team_id", "messages", "expires_at", "open_stream", "stream_owner", "updated_at"}),
		}).Create(&ChatTranscriptRow{
			OrganizationID: transcript.OrganizationID, Platform: transcript.Platform, Ref: transcript.Ref,
			Account: transcript.Account, TeamID: transcript.TeamID, Messages: sealed, OpenStream: transcript.OpenStream, StreamOwner: transcript.StreamOwner,
			ExpiresAt: transcript.ExpiresAt.UTC(), UpdatedAt: now.UTC(),
		}).Error
	})
	if err != nil {
		return fmt.Errorf("save the transcript: %w", scrub(err))
	}

	return nil
}

// OpenStreams lists the replies that conversations on a platform left open.
func (c *ChatTranscripts) OpenStreams(ctx context.Context, platform string) ([]OpenStream, error) {
	db, _, err := c.open(ctx)
	if err != nil {
		return nil, err
	}

	var rows []ChatTranscriptRow
	if err := db.Select("organization_id", "platform", "ref", "open_stream", "stream_owner", "updated_at").
		Where("platform = ? AND open_stream <> ''", platform).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list the open streams: %w", scrub(err))
	}
	open := make([]OpenStream, 0, len(rows))
	for _, row := range rows {
		open = append(open, OpenStream{OrganizationID: row.OrganizationID, Platform: row.Platform, Ref: row.Ref, Stream: row.OpenStream, Owner: row.StreamOwner, OpenedAt: row.UpdatedAt.UTC()})
	}

	return open, nil
}

// CloseStream records that a conversation's open reply was ended, and keeps
// the conversation.
func (c *ChatTranscripts) CloseStream(ctx context.Context, organization uint, platform, ref string) error {
	db, _, err := c.open(ctx)
	if err != nil {
		return err
	}

	err = db.Model(&ChatTranscriptRow{}).
		Where("organization_id = ? AND platform = ? AND ref = ?", organization, platform, ref).
		Updates(map[string]any{"open_stream": "", "stream_owner": ""}).Error
	if err != nil {
		return fmt.Errorf("close the open stream: %w", scrub(err))
	}

	return nil
}

// purgeAccountTranscripts deletes what a chat account's conversations hold.
func purgeAccountTranscripts(tx *gorm.DB, organization uint, platform, account string) error {
	return tx.Where("organization_id = ? AND platform = ? AND account = ?", organization, platform, account).
		Delete(&ChatTranscriptRow{}).Error
}

// purgeOrganizationTranscripts deletes every transcript of an Organization's
// chat connection.
func purgeOrganizationTranscripts(tx *gorm.DB, organization uint, platform string) error {
	return tx.Where("organization_id = ? AND platform = ?", organization, platform).Delete(&ChatTranscriptRow{}).Error
}
