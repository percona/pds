package service_test

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/yaml"

	"github.com/percona/pds/adapter/internal/service"
)

type slackManifest struct {
	OAuth struct {
		RedirectURLs []string `json:"redirect_urls"`
		Scopes       struct {
			Bot []string `json:"bot"`
		} `json:"scopes"`
	} `json:"oauth_config"`
	Settings struct {
		Events struct {
			RequestURL string `json:"request_url"`
		} `json:"event_subscriptions"`
		Interactivity struct {
			RequestURL string `json:"request_url"`
		} `json:"interactivity"`
		TokenRotation bool `json:"token_rotation_enabled"`
	} `json:"settings"`
}

func TestTheShippedAppManifestMatchesWhatTheInstallAsksFor(t *testing.T) {
	raw, err := os.ReadFile("../../../deploy/slack/app-manifest.yaml")
	require.NoError(t, err)
	var manifest slackManifest
	require.NoError(t, yaml.Unmarshal(raw, &manifest))

	const placeholder = "PDS_PUBLIC_URL"
	assert.Equal(t, []string{placeholder + service.SlackCallbackPath}, manifest.OAuth.RedirectURLs)
	assert.ElementsMatch(t, service.SlackScopes(), manifest.OAuth.Scopes.Bot)
	assert.True(t, manifest.Settings.TokenRotation, "token rotation is on")

	prefix := placeholder + "/api/slack/"
	assert.True(t, strings.HasPrefix(manifest.Settings.Events.RequestURL, prefix))
	assert.True(t, strings.HasPrefix(manifest.Settings.Interactivity.RequestURL, prefix))
	assert.True(t, strings.HasPrefix(service.SlackCallbackPath, "/api/slack/"))
	assert.NotContains(t, manifest.OAuth.Scopes.Bot, "chat:write.public")
}
