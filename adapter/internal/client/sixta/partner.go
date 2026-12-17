package sixta

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// PartnerPath is the partner API's organizations collection.
const PartnerPath = "/partner/v1/organizations"

// CreateOrganizationInput names the Sixta organization to create.
type CreateOrganizationInput struct {
	// Name is the PDS Organization's name.
	Name string
	// ExternalID names the PDS install and Organization, so Sixta's side can be
	// matched back to it. Sixta holds one active or paused organization per
	// external id, and answers a second create with a conflict. Optional.
	ExternalID string
}

// Organization is a Sixta organization the partner API created.
type Organization struct {
	// ID names the organization in later partner calls.
	ID string
	// Token is the Organization token Connect takes as a bearer. It is a
	// secret: store it sealed and never log it.
	Token string
}

// CreateOrganization creates a Sixta organization and returns its id and
// token. Sixta shows the token once.
func (c *Client) CreateOrganization(ctx context.Context, in CreateOrganizationInput) (Organization, error) {
	if strings.TrimSpace(in.Name) == "" {
		return Organization{}, errors.New("sixta: organization name must not be blank")
	}

	body, err := marshal(struct {
		Name       string `json:"name"`
		ExternalID string `json:"external_id,omitempty"`
	}{in.Name, in.ExternalID})
	if err != nil {
		return Organization{}, fmt.Errorf("sixta: encode create organization: %w", err)
	}

	raw, err := c.partnerCall(ctx, "create organization", http.MethodPost, PartnerPath, body)
	if err != nil {
		return Organization{}, err
	}

	var created struct {
		ID    string `json:"id"`
		Token string `json:"token"`
	}
	if err := json.Unmarshal(raw, &created); err != nil || created.ID == "" || created.Token == "" {
		return Organization{}, fmt.Errorf("sixta: create organization: %w: no id and token in the answer", ErrBadResponse)
	}

	return Organization{ID: created.ID, Token: created.Token}, nil
}

// PauseOrganization stops Connect answering reads for the organization. Its
// token keeps working for the partner calls and answers 409 on /mcp.
func (c *Client) PauseOrganization(ctx context.Context, id string) error {
	return c.organizationAction(ctx, "pause organization", id, "pause")
}

// ResumeOrganization undoes a pause.
func (c *Client) ResumeOrganization(ctx context.Context, id string) error {
	return c.organizationAction(ctx, "resume organization", id, "resume")
}

// RevokeOrganization ends the organization: its token stops working and Sixta
// deletes what it holds for it.
func (c *Client) RevokeOrganization(ctx context.Context, id string) error {
	return c.organizationAction(ctx, "revoke organization", id, "revoke")
}

func (c *Client) organizationAction(ctx context.Context, op, id, action string) error {
	if strings.TrimSpace(id) == "" {
		return errors.New("sixta: organization id must not be blank")
	}

	_, err := c.partnerCall(ctx, op, http.MethodPost, PartnerPath+"/"+url.PathEscape(id)+"/"+action, nil)

	return err
}

func (c *Client) partnerCall(ctx context.Context, op, method, path string, body []byte) ([]byte, error) {
	if c.partner == "" {
		return nil, ErrNoPartnerCredential
	}

	return c.do(ctx, request{op: op, method: method, path: path, bearer: c.partner, body: body})
}
