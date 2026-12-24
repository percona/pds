package store_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/percona/pds/adapter/internal/store"
)

var transcriptNow = time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)

func openSealed(t *testing.T) *store.Store {
	t.Helper()

	cipher, err := store.NewCipher(testKey(61))
	require.NoError(t, err)
	db, err := store.Open(t.Context(), store.Options{URL: liveURL(t), Cipher: cipher})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, db.Migrate(t.Context()))

	return db
}

func transcriptOf(org uint, ref, account string) store.ChatTranscript {
	return store.ChatTranscript{
		OrganizationID: org, Platform: store.PlatformSlack, Ref: ref, Account: account, TeamID: 5,
		Messages:  []store.TranscriptMessage{{Role: "user", Content: "how is orders-dev?"}, {Role: "assistant", Content: "healthy"}},
		ExpiresAt: transcriptNow.Add(24 * time.Hour),
	}
}

func TestATranscriptIsFoundAgainByItsConnectionAndConversation(t *testing.T) {
	db := openSealed(t)
	org := nextOrg(t, db)
	require.NoError(t, db.Transcripts().Save(t.Context(), transcriptOf(org, "D1/1.1", "U1"), transcriptNow))

	got, err := db.Transcripts().Load(t.Context(), org, store.PlatformSlack, "D1/1.1", "U1", 5, transcriptNow)

	require.NoError(t, err)
	assert.Equal(t, transcriptOf(org, "D1/1.1", "U1").Messages, got.Messages)
	assert.Equal(t, uint(5), got.TeamID)
}

func TestSavingATranscriptAgainReplacesItsMessages(t *testing.T) {
	db := openSealed(t)
	org := nextOrg(t, db)
	first := transcriptOf(org, "D1/1.1", "U1")
	require.NoError(t, db.Transcripts().Save(t.Context(), first, transcriptNow))
	first.Messages = append(first.Messages, store.TranscriptMessage{Role: "user", Content: "and the backups?"})
	require.NoError(t, db.Transcripts().Save(t.Context(), first, transcriptNow))

	got, err := db.Transcripts().Load(t.Context(), org, store.PlatformSlack, "D1/1.1", "U1", 5, transcriptNow)

	require.NoError(t, err)
	assert.Len(t, got.Messages, 3)
}

func TestATranscriptIsSealedInTheRow(t *testing.T) {
	db := openSealed(t)
	org := nextOrg(t, db)
	row := transcriptOf(org, "D1/1.1", "U1")
	row.Messages[0].Content = "secret question about orders-dev"
	require.NoError(t, db.Transcripts().Save(t.Context(), row, transcriptNow))

	var rows []store.ChatTranscriptRow
	require.NoError(t, db.Gorm().WithContext(t.Context()).Where("organization_id = ?", org).Find(&rows).Error)

	require.Len(t, rows, 1)
	assert.True(t, store.Sealed(rows[0].Messages))
	assert.NotContains(t, rows[0].Messages, "secret")
}

func TestATranscriptPastItsExpiryIsGone(t *testing.T) {
	db := openSealed(t)
	org := nextOrg(t, db)
	require.NoError(t, db.Transcripts().Save(t.Context(), transcriptOf(org, "D1/1.1", "U1"), transcriptNow))

	_, err := db.Transcripts().Load(t.Context(), org, store.PlatformSlack, "D1/1.1", "U1", 5, transcriptNow.Add(24*time.Hour))

	assert.ErrorIs(t, err, store.ErrTranscriptNotFound)
}

func TestSavingDropsTheTranscriptsThatExpired(t *testing.T) {
	db := openSealed(t)
	org := nextOrg(t, db)
	require.NoError(t, db.Transcripts().Save(t.Context(), transcriptOf(org, "D1/old", "U1"), transcriptNow))

	later := transcriptNow.Add(25 * time.Hour)
	require.NoError(t, db.Transcripts().Save(t.Context(), transcriptOf(org, "D1/new", "U1"), later))

	var count int64
	require.NoError(t, db.Gorm().WithContext(t.Context()).Model(&store.ChatTranscriptRow{}).Where("organization_id = ?", org).Count(&count).Error)
	assert.Equal(t, int64(1), count)
}

func TestAnotherOrganizationsConversationIsNotFound(t *testing.T) {
	db := openSealed(t)
	org, other := nextOrg(t, db), nextOrg(t, db)
	require.NoError(t, db.Transcripts().Save(t.Context(), transcriptOf(org, "D1/1.1", "U1"), transcriptNow))

	_, err := db.Transcripts().Load(t.Context(), other, store.PlatformSlack, "D1/1.1", "U1", 5, transcriptNow)

	assert.ErrorIs(t, err, store.ErrTranscriptNotFound)
}

func transcriptSession(t *testing.T, org uint, user string) store.AgentSession {
	t.Helper()

	session := sampleSession(t, user)
	session.OrganizationID, session.ClientKind = org, store.ChatSessionKind
	session.ChatWorkspace, session.ChatUser = "T1", user
	session.UserID = uint(len(user)) + org

	return session
}

func countTranscripts(t *testing.T, db *store.Store, org uint) int64 {
	t.Helper()

	var count int64
	require.NoError(t, db.Gorm().WithContext(t.Context()).Model(&store.ChatTranscriptRow{}).Where("organization_id = ?", org).Count(&count).Error)

	return count
}

func TestEndingAChatSessionPurgesThatPersonsTranscriptsOnly(t *testing.T) {
	db := openSealed(t)
	org := nextOrg(t, db)
	ana, bo := transcriptSession(t, org, "U1"), transcriptSession(t, org, "U22")
	linkChat(t, db, ana)
	linkChat(t, db, bo)
	require.NoError(t, db.Transcripts().Save(t.Context(), transcriptOf(org, "D1/1", "U1"), transcriptNow))
	require.NoError(t, db.Transcripts().Save(t.Context(), transcriptOf(org, "D1/2", "U22"), transcriptNow))

	require.NoError(t, db.OAuth().DeleteAgentSession(t.Context(), ana.ID))

	_, err := db.Transcripts().Load(t.Context(), org, store.PlatformSlack, "D1/1", "U1", 5, transcriptNow)
	assert.ErrorIs(t, err, store.ErrTranscriptNotFound)
	_, err = db.Transcripts().Load(t.Context(), org, store.PlatformSlack, "D1/2", "U22", 5, transcriptNow)
	assert.NoError(t, err)
}

func TestDisconnectingTheWorkspacePurgesEveryTranscriptOfTheOrganization(t *testing.T) {
	db := openSealed(t)
	org, other := nextOrg(t, db), nextOrg(t, db)
	require.NoError(t, db.Transcripts().Save(t.Context(), transcriptOf(org, "D1/1", "U1"), transcriptNow))
	require.NoError(t, db.Transcripts().Save(t.Context(), transcriptOf(org, "D1/2", "U22"), transcriptNow))
	require.NoError(t, db.Transcripts().Save(t.Context(), transcriptOf(other, "D1/1", "U1"), transcriptNow))

	require.NoError(t, db.OAuth().DeleteChatSessions(t.Context(), org))

	assert.Zero(t, countTranscripts(t, db, org))
	assert.Equal(t, int64(1), countTranscripts(t, db, other))
}

func TestLinkingAgainPurgesTheTranscriptsOfTheLinkItReplaces(t *testing.T) {
	db := openSealed(t)
	org := nextOrg(t, db)
	old := transcriptSession(t, org, "U1")
	linkChat(t, db, old)
	require.NoError(t, db.Transcripts().Save(t.Context(), transcriptOf(org, "D1/1", "U1"), transcriptNow))

	renewed := transcriptSession(t, org, "U1")
	_, err := db.OAuth().ReplaceChatSession(t.Context(), renewed)
	require.NoError(t, err)

	assert.Zero(t, countTranscripts(t, db, org))
}

func nextOrg(t *testing.T, db *store.Store) uint {
	t.Helper()

	return organizationOf(t, db, nextTeam(t, db))
}

func linkChat(t *testing.T, db *store.Store, session store.AgentSession) {
	t.Helper()

	_, err := db.OAuth().ReplaceChatSession(t.Context(), session)
	require.NoError(t, err)
}

func TestASavedOpenStreamIsListedUntilItIsClosed(t *testing.T) {
	db := openSealed(t)
	org := nextOrg(t, db)
	open := transcriptOf(org, "D1/1.1", "U1")
	open.OpenStream = "T1/D1/1.2"
	open.StreamOwner = "replica-a"
	require.NoError(t, db.Transcripts().Save(t.Context(), open, transcriptNow))
	require.NoError(t, db.Transcripts().Save(t.Context(), transcriptOf(org, "D2/2.1", "U2"), transcriptNow))

	listed, err := db.Transcripts().OpenStreams(t.Context(), store.PlatformSlack)
	require.NoError(t, err)
	assert.Contains(t, listed, store.OpenStream{OrganizationID: org, Platform: store.PlatformSlack, Ref: "D1/1.1", Stream: "T1/D1/1.2", Owner: "replica-a", OpenedAt: transcriptNow})

	require.NoError(t, db.Transcripts().CloseStream(t.Context(), org, store.PlatformSlack, "D1/1.1"))
	listed, err = db.Transcripts().OpenStreams(t.Context(), store.PlatformSlack)
	require.NoError(t, err)
	for _, stream := range listed {
		assert.NotEqual(t, org, stream.OrganizationID)
	}
	got, err := db.Transcripts().Load(t.Context(), org, store.PlatformSlack, "D1/1.1", "U1", 5, transcriptNow)
	require.NoError(t, err)
	assert.Len(t, got.Messages, 2, "closing a stream keeps the conversation")
	assert.Empty(t, got.OpenStream)
}

func TestATranscriptIsOnlyReadByItsAccountInItsTeam(t *testing.T) {
	db := openSealed(t)
	org := nextOrg(t, db)
	require.NoError(t, db.Transcripts().Save(t.Context(), transcriptOf(org, "D1/1.1", "U1"), transcriptNow))

	_, err := db.Transcripts().Load(t.Context(), org, store.PlatformSlack, "D1/1.1", "U1", 5, transcriptNow)
	require.NoError(t, err)
	_, err = db.Transcripts().Load(t.Context(), org, store.PlatformSlack, "D1/1.1", "U1", 6, transcriptNow)
	assert.ErrorIs(t, err, store.ErrTranscriptNotFound, "the person acts in another Team now")
	_, err = db.Transcripts().Load(t.Context(), org, store.PlatformSlack, "D1/1.1", "U2", 5, transcriptNow)
	assert.ErrorIs(t, err, store.ErrTranscriptNotFound, "another person in the same thread")
}
