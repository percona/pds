package sixta_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/percona/pds/adapter/internal/client/sixta"
	"github.com/percona/pds/adapter/internal/client/sixta/sixtatest"
)

func TestCreateOrganizationReturnsTheIdAndTheToken(t *testing.T) {
	fake := sixtatest.NewServer(t)
	client := fake.Client(t)

	org, err := client.CreateOrganization(t.Context(), sixta.CreateOrganizationInput{
		Name:       "Acme",
		ExternalID: "org-1",
	})

	require.NoError(t, err)
	assert.NotEmpty(t, org.ID)
	assert.NotEmpty(t, org.Token)
	assert.Equal(t, sixtatest.StatusActive, fake.OrganizationStatus(org.ID))
}

func TestCreateOrganizationSendsThePartnerCredentialAndTheName(t *testing.T) {
	fake := sixtatest.NewServer(t)
	client := fake.Client(t)

	_, err := client.CreateOrganization(t.Context(), sixta.CreateOrganizationInput{Name: "Acme", ExternalID: "org-1"})

	require.NoError(t, err)
	got := fake.PartnerRequests()
	require.Len(t, got, 1)
	assert.Equal(t, "Bearer "+sixtatest.PartnerCredential, got[0].Authorization)
	assert.Equal(t, "POST /partner/v1/organizations", got[0].Route)
	assert.JSONEq(t, `{"name":"Acme","external_id":"org-1"}`, got[0].Body)
}

func TestCreateOrganizationRefusesABlankName(t *testing.T) {
	client := sixtatest.NewServer(t).Client(t)

	_, err := client.CreateOrganization(t.Context(), sixta.CreateOrganizationInput{})

	require.Error(t, err)
}

func TestPartnerCallsNeedAPartnerCredential(t *testing.T) {
	fake := sixtatest.NewServer(t)
	client, err := sixta.New(sixta.Options{BaseURL: fake.URL})
	require.NoError(t, err)

	_, createErr := client.CreateOrganization(t.Context(), sixta.CreateOrganizationInput{Name: "Acme"})
	pauseErr := client.PauseOrganization(t.Context(), "org_1")

	assert.ErrorIs(t, createErr, sixta.ErrNoPartnerCredential)
	assert.ErrorIs(t, pauseErr, sixta.ErrNoPartnerCredential)
	assert.Empty(t, fake.PartnerRequests(), "nothing is sent without a credential")
}

func TestPartnerCallsReportARefusedCredential(t *testing.T) {
	fake := sixtatest.NewServer(t)
	client, err := sixta.New(sixta.Options{BaseURL: fake.URL, PartnerCredential: "wrong-credential"})
	require.NoError(t, err)

	_, createErr := client.CreateOrganization(t.Context(), sixta.CreateOrganizationInput{Name: "Acme"})

	require.ErrorIs(t, createErr, sixta.ErrPartnerRefused)
	assert.NotContains(t, createErr.Error(), "wrong-credential")
}

func TestPauseResumeAndRevokeMoveTheOrganizationThroughItsStates(t *testing.T) {
	fake := sixtatest.NewServer(t)
	client := fake.Client(t)
	org, err := client.CreateOrganization(t.Context(), sixta.CreateOrganizationInput{Name: "Acme"})
	require.NoError(t, err)

	require.NoError(t, client.PauseOrganization(t.Context(), org.ID))
	assert.Equal(t, sixtatest.StatusPaused, fake.OrganizationStatus(org.ID))

	require.NoError(t, client.ResumeOrganization(t.Context(), org.ID))
	assert.Equal(t, sixtatest.StatusActive, fake.OrganizationStatus(org.ID))

	require.NoError(t, client.RevokeOrganization(t.Context(), org.ID))
	assert.Equal(t, sixtatest.StatusRevoked, fake.OrganizationStatus(org.ID))
}

func TestPartnerCallsOnAnUnknownOrganizationAreNotFound(t *testing.T) {
	client := sixtatest.NewServer(t).Client(t)

	for name, call := range map[string]func() error{
		"pause":  func() error { return client.PauseOrganization(t.Context(), "org_missing") },
		"resume": func() error { return client.ResumeOrganization(t.Context(), "org_missing") },
		"revoke": func() error { return client.RevokeOrganization(t.Context(), "org_missing") },
	} {
		t.Run(name, func(t *testing.T) {
			assert.ErrorIs(t, call(), sixta.ErrNotFound)
		})
	}
}

func TestPartnerCallsEscapeTheOrganizationID(t *testing.T) {
	fake := sixtatest.NewServer(t)
	client := fake.Client(t)

	_ = client.PauseOrganization(t.Context(), "../organizations/x")

	got := fake.PartnerRequests()
	require.Len(t, got, 1)
	assert.Equal(t, "POST /partner/v1/organizations/{id}/pause", got[0].Route)
}

func TestPartnerCallsRefuseABlankOrganizationID(t *testing.T) {
	client := sixtatest.NewServer(t).Client(t)

	assert.Error(t, client.PauseOrganization(t.Context(), " "))
}

func TestPartnerCallsMapServerFailuresToTypedErrors(t *testing.T) {
	fake := sixtatest.NewServer(t)
	client := fake.Client(t)
	fake.FailPartner(503, "")

	_, err := client.CreateOrganization(t.Context(), sixta.CreateOrganizationInput{Name: "Acme"})

	assert.ErrorIs(t, err, sixta.ErrUnavailable)
}
