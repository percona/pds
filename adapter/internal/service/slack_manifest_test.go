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
	Features struct {
		AssistantView struct {
			Description string `json:"assistant_description"`
		} `json:"assistant_view"`
		AppHome struct {
			HomeTab bool `json:"home_tab_enabled"`
		} `json:"app_home"`
	} `json:"features"`
	OAuth struct {
		RedirectURLs []string `json:"redirect_urls"`
		Scopes       struct {
			Bot []string `json:"bot"`
		} `json:"scopes"`
	} `json:"oauth_config"`
	Settings struct {
		Events struct {
			RequestURL string   `json:"request_url"`
			BotEvents  []string `json:"bot_events"`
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
	assert.NotEmpty(t, manifest.Features.AssistantView.Description, "conversations run in Slack's agent view")
	assert.True(t, manifest.Features.AppHome.HomeTab, "App Home shows who the person is connected as")
	assert.ElementsMatch(t, []string{
		"message.im", "agent_session_stopped", "app_home_opened", "user_change", "app_uninstalled", "tokens_revoked",
	}, manifest.Settings.Events.BotEvents)

	prefix := placeholder + "/api/slack/"
	assert.True(t, strings.HasPrefix(manifest.Settings.Events.RequestURL, prefix))
	assert.True(t, strings.HasPrefix(manifest.Settings.Interactivity.RequestURL, prefix))
	assert.True(t, strings.HasPrefix(service.SlackCallbackPath, "/api/slack/"))
	assert.NotContains(t, manifest.OAuth.Scopes.Bot, "chat:write.public")
}
