// Package slack is the adapter's one connection to the Slack Web API: the
// install exchange and token revocation. Every error it returns is safe to
// log: it names Slack's error code or the HTTP status and never a token, a
// secret or a response body.
package slack

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// DefaultBaseURL is Slack's API host.
const DefaultBaseURL = "https://slack.com"

const (
	requestTimeout = 15 * time.Second
	// maxBody bounds what is read from Slack.
	maxBody = 1 << 20
)

// ErrRefused means Slack answered and said no, as opposed to not answering.
var ErrRefused = errors.New("slack refused the request")

// Options configures a client. HTTP and BaseURL exist so a test reaches a fake.
type Options struct {
	BaseURL string
	HTTP    *http.Client
}

// Client calls the Slack Web API.
type Client struct {
	baseURL string
	http    *http.Client
}

// New returns a client.
func New(opts Options) *Client {
	base := strings.TrimRight(strings.TrimSpace(opts.BaseURL), "/")
	if base == "" {
		base = DefaultBaseURL
	}
	httpClient := opts.HTTP
	if httpClient == nil {
		httpClient = &http.Client{Timeout: requestTimeout}
	}

	return &Client{baseURL: base, http: httpClient}
}

// Install is what Slack hands back for an authorization code.
type Install struct {
	BotToken      string
	RefreshToken  string
	ExpiresIn     int
	BotUserID     string
	AppID         string
	WorkspaceID   string
	WorkspaceName string
}

type accessResponse struct {
	OK           bool   `json:"ok"`
	Error        string `json:"error"`
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int    `json:"expires_in"`
	BotUserID    string `json:"bot_user_id"`
	AppID        string `json:"app_id"`
	Team         struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"team"`
}

// Exchange trades an authorization code for the workspace's bot token. The
// credentials travel in the form body, never the query.
func (c *Client) Exchange(ctx context.Context, clientID, clientSecret, code, redirectURI string) (Install, error) {
	form := url.Values{
		"client_id":     {clientID},
		"client_secret": {clientSecret},
		"code":          {code},
		"redirect_uri":  {redirectURI},
	}

	var out accessResponse
	if err := c.call(ctx, "oauth.v2.access", "", form, &out); err != nil {
		return Install{}, err
	}
	if !out.OK {
		return Install{}, fmt.Errorf("slack: oauth.v2.access refused: %s", safeCode(out.Error))
	}
	if out.AccessToken == "" || out.RefreshToken == "" || out.Team.ID == "" {
		return Install{}, errors.New("slack: oauth.v2.access answered without a rotating bot token and a workspace")
	}

	return Install{
		BotToken: out.AccessToken, RefreshToken: out.RefreshToken, ExpiresIn: out.ExpiresIn,
		BotUserID: out.BotUserID, AppID: out.AppID, WorkspaceID: out.Team.ID, WorkspaceName: out.Team.Name,
	}, nil
}

// Rotation is the new token pair Slack hands back for a refresh token. Each
// refresh token works once, so the pair replaces the old one whole.
type Rotation struct {
	BotToken     string
	RefreshToken string
	ExpiresIn    int
}

// Refresh trades a refresh token for a new bot token and refresh token. An
// answer from Slack that says no wraps ErrRefused; a request that did not
// complete does not, so a caller can tell a rejected connection from an outage.
func (c *Client) Refresh(ctx context.Context, clientID, clientSecret, refreshToken string) (Rotation, error) {
	form := url.Values{
		"client_id":     {clientID},
		"client_secret": {clientSecret},
		"grant_type":    {"refresh_token"},
		"refresh_token": {refreshToken},
	}

	var out accessResponse
	if err := c.call(ctx, "oauth.v2.access", "", form, &out); err != nil {
		return Rotation{}, err
	}
	if !out.OK {
		return Rotation{}, fmt.Errorf("slack: oauth.v2.access refresh: %s: %w", safeCode(out.Error), ErrRefused)
	}
	if out.AccessToken == "" || out.RefreshToken == "" {
		return Rotation{}, errors.New("slack: oauth.v2.access answered a refresh without a new token pair")
	}

	return Rotation{BotToken: out.AccessToken, RefreshToken: out.RefreshToken, ExpiresIn: out.ExpiresIn}, nil
}

// Revoke invalidates a bot token with Slack. A token Slack no longer knows is
// already revoked, which is what the caller wanted.
func (c *Client) Revoke(ctx context.Context, token string) error {
	var out struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := c.call(ctx, "auth.revoke", token, nil, &out); err != nil {
		return err
	}
	if out.OK {
		return nil
	}
	switch out.Error {
	case "token_revoked", "invalid_auth", "account_inactive":
		return nil
	}

	return fmt.Errorf("slack: auth.revoke refused: %s", safeCode(out.Error))
}

func (c *Client) call(ctx context.Context, method, bearer string, form url.Values, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/api/"+method, strings.NewReader(form.Encode()))
	if err != nil {
		return fmt.Errorf("slack: build the %s request: %w", method, err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		// A transport error can carry the URL but never the form or the header.
		var transport *url.Error
		if errors.As(err, &transport) {
			err = transport.Err
		}

		return fmt.Errorf("slack: %s did not complete: %w", method, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("slack: %s answered %d", method, resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(out); err != nil {
		return fmt.Errorf("slack: %s answered something unreadable", method)
	}

	return nil
}

// safeCode keeps a Slack error code to the characters a code uses, so nothing
// else Slack sends reaches a log.
func safeCode(code string) string {
	if len(code) > 64 {
		return "unknown"
	}
	for _, r := range code {
		if (r < 'a' || r > 'z') && r != '_' && (r < '0' || r > '9') {
			return "unknown"
		}
	}
	if code == "" {
		return "unknown"
	}

	return code
}

// User is a Slack account as the app needs it to link a person.
type User struct {
	DisplayName string
	// Email is empty when the app may not read it or the account has none.
	Email string
	// Member is true for a full member of the workspace: not a guest, not an
	// external user from another workspace, not a bot and not deleted.
	Member bool
}

// UserInfo reads one account of a workspace.
func (c *Client) UserInfo(ctx context.Context, token, workspaceID, userID string) (User, error) {
	var out struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
		User  struct {
			TeamID            string `json:"team_id"`
			Deleted           bool   `json:"deleted"`
			IsBot             bool   `json:"is_bot"`
			IsRestricted      bool   `json:"is_restricted"`
			IsUltraRestricted bool   `json:"is_ultra_restricted"`
			IsStranger        bool   `json:"is_stranger"`
			Profile           struct {
				DisplayName string `json:"display_name"`
				RealName    string `json:"real_name"`
				Email       string `json:"email"`
			} `json:"profile"`
		} `json:"user"`
	}
	if err := c.call(ctx, "users.info", token, url.Values{"user": {userID}}, &out); err != nil {
		return User{}, err
	}
	if !out.OK {
		return User{}, refused("users.info", out.Error)
	}

	u := out.User
	name := u.Profile.DisplayName
	if name == "" {
		name = u.Profile.RealName
	}

	return User{
		DisplayName: name, Email: u.Profile.Email,
		Member: !u.Deleted && !u.IsBot && !u.IsRestricted && !u.IsUltraRestricted && !u.IsStranger &&
			(u.TeamID == "" || u.TeamID == workspaceID),
	}, nil
}

// PostMessage posts text to a channel, in a thread when thread is set. Links
// and media are not expanded.
func (c *Client) PostMessage(ctx context.Context, token, channel, thread, text string) error {
	form := url.Values{"channel": {channel}, "text": {text}, "unfurl_links": {"false"}, "unfurl_media": {"false"}}
	if thread != "" {
		form.Set("thread_ts", thread)
	}

	return c.send(ctx, "chat.postMessage", token, form)
}

// PostEphemeral posts a message only one person sees. blocks may be nil.
func (c *Client) PostEphemeral(ctx context.Context, token, channel, user, thread, text string, blocks []map[string]any) error {
	form := url.Values{"channel": {channel}, "user": {user}, "text": {text}}
	if thread != "" {
		form.Set("thread_ts", thread)
	}
	if blocks != nil {
		encoded, err := json.Marshal(blocks)
		if err != nil {
			return fmt.Errorf("slack: encode the blocks: %w", err)
		}
		form.Set("blocks", string(encoded))
	}

	return c.send(ctx, "chat.postEphemeral", token, form)
}

// PublishHome replaces a person's home view of the app.
func (c *Client) PublishHome(ctx context.Context, token, userID string, view map[string]any) error {
	encoded, err := json.Marshal(view)
	if err != nil {
		return fmt.Errorf("slack: encode the view: %w", err)
	}

	return c.send(ctx, "views.publish", token, url.Values{"user_id": {userID}, "view": {string(encoded)}})
}

// send calls a method whose answer is only whether Slack accepted it.
func (c *Client) send(ctx context.Context, method, token string, form url.Values) error {
	var out struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := c.call(ctx, method, token, form, &out); err != nil {
		return err
	}
	if !out.OK {
		return refused(method, out.Error)
	}

	return nil
}

func refused(method, code string) error {
	return fmt.Errorf("slack: %s refused: %s: %w", method, safeCode(code), ErrRefused)
}
