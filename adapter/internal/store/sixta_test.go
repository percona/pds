package store_test

import (
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/percona/pds/adapter/internal/store"
)

const sixtaTestToken = "sixta-org-token-4f2a"

func newSixtaStore(t *testing.T) (*store.Sixta, store.Placement) {
	t.Helper()

	db, admin := newOrganizationWithAdmin(t)
	cipher, err := store.NewCipher(testKey(51))
	require.NoError(t, err)

	return db.Sixta(cipher), admin
}

func partnerConnection(org uint) store.SixtaConnect {
	return store.SixtaConnect{
		OrganizationID: org, Source: store.SixtaSourcePartner, SixtaOrganizationID: "org_1",
		Token: sixtaTestToken, EnabledBy: "Ada", Now: time.Now(),
	}
}

func TestSixtaConnectStoresAnEnabledConnectionAndOpensItsToken(t *testing.T) {
	sixta, admin := newSixtaStore(t)

	require.NoError(t, sixta.Connect(t.Context(), partnerConnection(admin.OrganizationID)))

	got, err := sixta.Get(t.Context(), admin.OrganizationID)
	require.NoError(t, err)
	assert.Equal(t, store.SixtaEnabled, got.State)
	assert.Equal(t, store.SixtaSourcePartner, got.Source)
	assert.Equal(t, "org_1", got.SixtaOrganizationID)
	assert.Equal(t, "Ada", got.EnabledBy)

	token, err := sixta.Token(t.Context(), admin.OrganizationID)
	require.NoError(t, err)
	assert.Equal(t, sixtaTestToken, token)
}

func TestSixtaKeepsTheTokenSealedAtRest(t *testing.T) {
	db, admin := newOrganizationWithAdmin(t)
	cipher, err := store.NewCipher(testKey(52))
	require.NoError(t, err)
	sixta := db.Sixta(cipher)
	require.NoError(t, sixta.Connect(t.Context(), partnerConnection(admin.OrganizationID)))

	var row store.SixtaConnection
	require.NoError(t, db.Gorm().WithContext(t.Context()).Take(&row, admin.OrganizationID).Error)

	assert.True(t, store.Sealed(row.Sealed))
	assert.NotContains(t, row.Sealed, sixtaTestToken)
}

func TestSixtaTokenDoesNotOpenInAnotherOrganizationsRow(t *testing.T) {
	db, admin := newOrganizationWithAdmin(t)
	other, err := db.Identity().CreateOrganization(t.Context(), newcomer("auth0|grace", "Globex"), time.Now())
	require.NoError(t, err)
	cipher, err := store.NewCipher(testKey(53))
	require.NoError(t, err)
	sixta := db.Sixta(cipher)
	require.NoError(t, sixta.Connect(t.Context(), partnerConnection(admin.OrganizationID)))
	second := partnerConnection(other.OrganizationID)
	second.Token = "another-token"
	require.NoError(t, sixta.Connect(t.Context(), second))

	var stolen store.SixtaConnection
	require.NoError(t, db.Gorm().WithContext(t.Context()).Take(&stolen, admin.OrganizationID).Error)
	require.NoError(t, db.Gorm().WithContext(t.Context()).Model(&store.SixtaConnection{}).
		Where("organization_id = ?", other.OrganizationID).Update("sealed", stolen.Sealed).Error)

	_, err = sixta.Token(t.Context(), other.OrganizationID)

	require.ErrorIs(t, err, store.ErrUnsealable)
}

func TestSixtaGetForAnOrganizationWithNoConnectionIsNotConnected(t *testing.T) {
	sixta, admin := newSixtaStore(t)

	_, err := sixta.Get(t.Context(), admin.OrganizationID)
	require.ErrorIs(t, err, store.ErrSixtaNotConnected)

	_, err = sixta.Token(t.Context(), admin.OrganizationID)
	require.ErrorIs(t, err, store.ErrSixtaNotConnected)
}

func TestSixtaConnectRefusesAnEnabledConnectionUnlessItReplaces(t *testing.T) {
	sixta, admin := newSixtaStore(t)
	require.NoError(t, sixta.Connect(t.Context(), partnerConnection(admin.OrganizationID)))

	err := sixta.Connect(t.Context(), partnerConnection(admin.OrganizationID))
	require.ErrorIs(t, err, store.ErrSixtaConnected)

	replacement := partnerConnection(admin.OrganizationID)
	replacement.Source = store.SixtaSourcePasted
	replacement.Token = "pasted-token"
	replacement.Replace = true
	require.NoError(t, sixta.Connect(t.Context(), replacement))

	token, err := sixta.Token(t.Context(), admin.OrganizationID)
	require.NoError(t, err)
	assert.Equal(t, "pasted-token", token)
}

func TestSixtaTwoEnablesAtOnceStoreOneConnection(t *testing.T) {
	sixta, admin := newSixtaStore(t)

	var wg sync.WaitGroup
	errs := make([]error, 2)
	for n := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[n] = sixta.Connect(t.Context(), partnerConnection(admin.OrganizationID))
		}()
	}
	wg.Wait()

	succeeded := 0
	for _, err := range errs {
		if err == nil {
			succeeded++
		} else {
			require.ErrorIs(t, err, store.ErrSixtaConnected)
		}
	}
	assert.Equal(t, 1, succeeded)
}

func TestSixtaConnectAfterDisableStartsAgainAndClearsTheAllowance(t *testing.T) {
	sixta, admin := newSixtaStore(t)
	org := admin.OrganizationID
	require.NoError(t, sixta.Connect(t.Context(), partnerConnection(org)))
	require.NoError(t, sixta.SaveAllowance(t.Context(), org, store.SixtaAllowance{Used: 3, Limit: 30}, time.Now()))
	require.NoError(t, sixta.Transition(t.Context(), org, []string{store.SixtaEnabled}, store.SixtaDisabled, time.Now()))

	again := partnerConnection(org)
	again.Token = "second-token"
	require.NoError(t, sixta.Connect(t.Context(), again))

	got, err := sixta.Get(t.Context(), org)
	require.NoError(t, err)
	assert.Equal(t, store.SixtaEnabled, got.State)
	assert.Nil(t, got.AllowanceAt)
}

func TestSixtaTransitionMovesBetweenStatesOnlyFromTheNamedOnes(t *testing.T) {
	sixta, admin := newSixtaStore(t)
	org := admin.OrganizationID
	require.NoError(t, sixta.Connect(t.Context(), partnerConnection(org)))

	require.NoError(t, sixta.Transition(t.Context(), org, []string{store.SixtaEnabled}, store.SixtaPaused, time.Now()))
	got, err := sixta.Get(t.Context(), org)
	require.NoError(t, err)
	assert.Equal(t, store.SixtaPaused, got.State)

	err = sixta.Transition(t.Context(), org, []string{store.SixtaEnabled}, store.SixtaPaused, time.Now())
	require.ErrorIs(t, err, store.ErrSixtaState)

	require.NoError(t, sixta.Transition(t.Context(), org, []string{store.SixtaPaused}, store.SixtaEnabled, time.Now()))
}

func TestSixtaTransitionForAnOrganizationWithNoConnectionIsNotConnected(t *testing.T) {
	sixta, admin := newSixtaStore(t)

	err := sixta.Transition(t.Context(), admin.OrganizationID, []string{store.SixtaEnabled}, store.SixtaPaused, time.Now())

	require.ErrorIs(t, err, store.ErrSixtaNotConnected)
}

func TestSixtaDisablingDropsTheTokenAndKeepsTheRow(t *testing.T) {
	sixta, admin := newSixtaStore(t)
	org := admin.OrganizationID
	require.NoError(t, sixta.Connect(t.Context(), partnerConnection(org)))

	require.NoError(t, sixta.Transition(t.Context(), org, []string{store.SixtaEnabled, store.SixtaPaused}, store.SixtaDisabled, time.Now()))

	got, err := sixta.Get(t.Context(), org)
	require.NoError(t, err)
	assert.Equal(t, store.SixtaDisabled, got.State)
	assert.Empty(t, got.Sealed)
	_, err = sixta.Token(t.Context(), org)
	require.ErrorIs(t, err, store.ErrSixtaNotConnected)
}

func TestSixtaSaveAllowanceKeepsTheLatest(t *testing.T) {
	sixta, admin := newSixtaStore(t)
	org := admin.OrganizationID
	require.NoError(t, sixta.Connect(t.Context(), partnerConnection(org)))
	resets := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	at := time.Date(2026, 12, 9, 9, 0, 0, 0, time.UTC)

	require.NoError(t, sixta.SaveAllowance(t.Context(), org, store.SixtaAllowance{Used: 11, Limit: 30}, at.Add(-time.Hour)))
	require.NoError(t, sixta.SaveAllowance(t.Context(), org, store.SixtaAllowance{
		Used: 12, Limit: 30, ResetsAt: resets, TalkToSixtaURL: "https://sixta.example/talk",
	}, at))

	got, err := sixta.Get(t.Context(), org)
	require.NoError(t, err)
	assert.Equal(t, 12, got.AllowanceUsed)
	assert.Equal(t, 30, got.AllowanceLimit)
	require.NotNil(t, got.AllowanceResetsAt)
	assert.True(t, resets.Equal(*got.AllowanceResetsAt))
	assert.Equal(t, "https://sixta.example/talk", got.AllowanceTalkURL)
	require.NotNil(t, got.AllowanceAt)
	assert.True(t, at.Equal(*got.AllowanceAt))
}

func TestSixtaSaveAllowanceForAnOrganizationWithNoConnectionIsNotConnected(t *testing.T) {
	sixta, admin := newSixtaStore(t)

	err := sixta.SaveAllowance(t.Context(), admin.OrganizationID, store.SixtaAllowance{Used: 1, Limit: 2}, time.Now())

	require.ErrorIs(t, err, store.ErrSixtaNotConnected)
}

func TestSixtaRemoveDeletesTheRow(t *testing.T) {
	sixta, admin := newSixtaStore(t)
	org := admin.OrganizationID
	require.NoError(t, sixta.Connect(t.Context(), partnerConnection(org)))

	require.NoError(t, sixta.Remove(t.Context(), org))
	require.NoError(t, sixta.Remove(t.Context(), org))

	_, err := sixta.Get(t.Context(), org)
	require.ErrorIs(t, err, store.ErrSixtaNotConnected)
}

func TestSixtaOneOrganizationCannotReadAnothers(t *testing.T) {
	db, admin := newOrganizationWithAdmin(t)
	other, err := db.Identity().CreateOrganization(t.Context(), newcomer("auth0|grace", "Globex"), time.Now())
	require.NoError(t, err)
	cipher, err := store.NewCipher(testKey(54))
	require.NoError(t, err)
	sixta := db.Sixta(cipher)
	require.NoError(t, sixta.Connect(t.Context(), partnerConnection(admin.OrganizationID)))

	_, err = sixta.Get(t.Context(), other.OrganizationID)

	require.ErrorIs(t, err, store.ErrSixtaNotConnected)
}

func TestSixtaConnectWithoutAKeyRefusesToStoreAToken(t *testing.T) {
	db, admin := newOrganizationWithAdmin(t)

	err := db.Sixta(nil).Connect(t.Context(), partnerConnection(admin.OrganizationID))

	require.Error(t, err)
	assert.NotContains(t, err.Error(), sixtaTestToken)
}

func TestSixtaBeforeTheDatabaseConnectsReportsNotConnected(t *testing.T) {
	starter := store.Start(t.Context(), store.Options{
		URL:            "postgres://hub:hunter2@127.0.0.1:1/hub?sslmode=disable",
		ConnectTimeout: time.Second,
		RetryBackoff:   time.Hour,
	})
	t.Cleanup(func() { _ = starter.Close() })

	_, err := store.NewLazy(starter, 1, nil).Sixta().Get(t.Context(), 1)

	require.ErrorIs(t, err, store.ErrNotConnected)
}
