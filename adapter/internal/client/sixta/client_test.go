package sixta_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/percona/pds/adapter/internal/client/sixta"
)

func TestNewDefaultsToSixtaConnectAndAMinuteTimeout(t *testing.T) {
	_, err := sixta.New(sixta.Options{})

	require.NoError(t, err)
	assert.Equal(t, "https://connect.sixta.ai", sixta.DefaultBaseURL)
	assert.Equal(t, time.Minute, sixta.DefaultTimeout)
}

func TestNewRefusesAddressesThatCouldLeakABearerToken(t *testing.T) {
	for name, base := range map[string]string{
		"no scheme":       "connect.sixta.ai",
		"ftp":             "ftp://connect.sixta.ai",
		"plain http":      "http://connect.sixta.ai",
		"no host":         "https://",
		"credentials":     "https://user:pass@connect.sixta.ai",
		"query":           "https://connect.sixta.ai?x=1",
		"malformed":       "https://exa mple.com",
		"loopback prefix": "http://127.0.0.1.example.com",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := sixta.New(sixta.Options{BaseURL: base})

			assert.Error(t, err)
		})
	}
}

func TestNewAllowsPlainHTTPOnLoopbackForTests(t *testing.T) {
	for _, base := range []string{"http://127.0.0.1:8080", "http://localhost:8080", "http://[::1]:8080"} {
		_, err := sixta.New(sixta.Options{BaseURL: base})

		assert.NoError(t, err, base)
	}
}

func TestClientDoesNotFollowRedirectsWithTheBearerToken(t *testing.T) {
	var followed bool
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { followed = true }))
	t.Cleanup(target.Close)
	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	t.Cleanup(redirector.Close)
	client, err := sixta.New(sixta.Options{BaseURL: redirector.URL})
	require.NoError(t, err)

	_, callErr := client.CallTool(t.Context(), "org-token", sixta.ToolCall{Name: "any_tool"})

	require.Error(t, callErr)
	assert.False(t, followed)
	assert.NotContains(t, callErr.Error(), "org-token")
}
