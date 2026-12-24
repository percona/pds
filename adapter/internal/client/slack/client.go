// Package slack is the adapter's one connection to the Slack Web API: the
// install exchange, token revocation and the channels the app is in. Every error it returns is safe to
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

// ErrNoAgentExperience means the workspace's Slack plan does not include the
// agent experience, so a thread cannot show a status or stream an answer.
var ErrNoAgentExperience = errors.New("the workspace has no agent experience")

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

// Channel is a public or private channel the app is a member of.
type Channel struct {
	ID      string
	Name    string
	Private bool
}

// maxChannelPages bounds the walk over a workspace's channels.
const maxChannelPages = 20

// Channels lists the public and private channels the bot is a member of. The
// app never joins one itself, so this is exactly the set it can post to.
func (c *Client) Channels(ctx context.Context, token string) ([]Channel, error) {
	var channels []Channel
	cursor := ""
	for range maxChannelPages {
		form := url.Values{
			"types":            {"public_channel,private_channel"},
			"exclude_archived": {"true"},
			"limit":            {"200"},
		}
		if cursor != "" {
			form.Set("cursor", cursor)
		}

		var out struct {
			OK       bool   `json:"ok"`
			Error    string `json:"error"`
			Channels []struct {
				ID      string `json:"id"`
				Name    string `json:"name"`
				Private bool   `json:"is_private"`
			} `json:"channels"`
			Metadata struct {
				NextCursor string `json:"next_cursor"`
			} `json:"response_metadata"`
		}
		if err := c.call(ctx, "users.conversations", token, form, &out); err != nil {
			return nil, err
		}
		if !out.OK {
			return nil, fmt.Errorf("slack: users.conversations refused: %s", safeCode(out.Error))
		}
		for _, channel := range out.Channels {
			channels = append(channels, Channel{ID: channel.ID, Name: channel.Name, Private: channel.Private})
		}

		cursor = out.Metadata.NextCursor
		if cursor == "" {
			return channels, nil
		}
	}

	return channels, nil
}

// Message is what a post or an edit carries: the blocks Slack shows, and the
// text it falls back to in a notification.
type Message struct {
	Text   string
	Blocks []map[string]any
}

// PostMessage posts a message to a channel, or into the thread of the message
// whose timestamp is threadTS, and returns the new message's timestamp. Link
// and media previews are off and nothing in the text is parsed into mentions
// or links.
func (c *Client) PostMessage(ctx context.Context, token, channel, threadTS string, message Message) (string, error) {
	form, err := messageForm(channel, message)
	if err != nil {
		return "", err
	}
	if threadTS != "" {
		form.Set("thread_ts", threadTS)
	}

	var out struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
		TS    string `json:"ts"`
	}
	if err := c.call(ctx, "chat.postMessage", token, form, &out); err != nil {
		return "", err
	}
	if !out.OK {
		return "", fmt.Errorf("slack: chat.postMessage %s: %w", safeCode(out.Error), ErrRefused)
	}
	if out.TS == "" {
		return "", errors.New("slack: chat.postMessage answered without a message timestamp")
	}

	return out.TS, nil
}

// UpdateMessage replaces the message with the given timestamp.
func (c *Client) UpdateMessage(ctx context.Context, token, channel, ts string, message Message) error {
	form, err := messageForm(channel, message)
	if err != nil {
		return err
	}
	form.Set("ts", ts)

	var out struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := c.call(ctx, "chat.update", token, form, &out); err != nil {
		return err
	}
	if !out.OK {
		return fmt.Errorf("slack: chat.update %s: %w", safeCode(out.Error), ErrRefused)
	}

	return nil
}

func messageForm(channel string, message Message) (url.Values, error) {
	form := url.Values{
		"channel":      {channel},
		"text":         {message.Text},
		"unfurl_links": {"false"},
		"unfurl_media": {"false"},
		"parse":        {"none"},
	}
	if len(message.Blocks) > 0 {
		blocks, err := json.Marshal(message.Blocks)
		if err != nil {
			return nil, fmt.Errorf("slack: encode the blocks: %w", err)
		}
		form.Set("blocks", string(blocks))
	}

	return form, nil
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

// PostEphemeral posts a message only one person sees, in a thread when thread
// is set.
func (c *Client) PostEphemeral(ctx context.Context, token, channel, user, thread string, message Message) error {
	form, err := messageForm(channel, message)
	if err != nil {
		return err
	}
	form.Set("user", user)
	if thread != "" {
		form.Set("thread_ts", thread)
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

// SetThreadStatus shows a status line under a thread of the app's direct
// message. Slack clears it when the app answers in the thread.
func (c *Client) SetThreadStatus(ctx context.Context, token, channel, threadTS, status string) error {
	return c.agent(ctx, "assistant.threads.setStatus", token, url.Values{
		"channel_id": {channel}, "thread_ts": {threadTS}, "status": {status},
	})
}

// StartStream opens a streamed message in a thread and returns its timestamp.
func (c *Client) StartStream(ctx context.Context, token, channel, threadTS, workspaceID, userID string) (string, error) {
	var out struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
		TS    string `json:"ts"`
	}
	form := url.Values{
		"channel": {channel}, "thread_ts": {threadTS}, "recipient_team_id": {workspaceID}, "recipient_user_id": {userID},
	}
	if err := c.call(ctx, "chat.startStream", token, form, &out); err != nil {
		return "", err
	}
	if !out.OK {
		return "", agentRefusal("chat.startStream", out.Error)
	}
	if out.TS == "" {
		return "", errors.New("slack: chat.startStream answered without a message timestamp")
	}

	return out.TS, nil
}

// AppendStream adds text to a streamed message.
func (c *Client) AppendStream(ctx context.Context, token, channel, ts, markdown string) error {
	return c.agent(ctx, "chat.appendStream", token, url.Values{"channel": {channel}, "ts": {ts}, "markdown_text": {markdown}})
}

// StopStream ends a streamed message.
func (c *Client) StopStream(ctx context.Context, token, channel, ts string) error {
	return c.agent(ctx, "chat.stopStream", token, url.Values{"channel": {channel}, "ts": {ts}})
}

func (c *Client) agent(ctx context.Context, method, token string, form url.Values) error {
	var out struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := c.call(ctx, method, token, form, &out); err != nil {
		return err
	}
	if !out.OK {
		return agentRefusal(method, out.Error)
	}

	return nil
}

// agentRefusal is a refusal of a method of the agent experience, which tells a
// plan without that experience from any other no.
func agentRefusal(method, code string) error {
	if code == "feature_not_enabled" || code == "paid_teams_only" {
		return fmt.Errorf("slack: %s refused: %s: %w: %w", method, safeCode(code), ErrNoAgentExperience, ErrRefused)
	}

	return refused(method, code)
}
