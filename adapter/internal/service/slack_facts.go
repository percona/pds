package service

import (
	"context"
	"fmt"
	"strings"

	slackclient "github.com/percona/pds/adapter/internal/client/slack"
)

// slackFallback is the text a notification shows for a message that is only
// blocks.
const slackFallback = "Details from PDS"

// Show posts facts in the thread, as a message of their own after the streamed
// answer.
func (p *SlackPlatform) Show(ctx context.Context, to ChatTarget, facts ChatFacts) error {
	token, err := p.token(ctx, to.WorkspaceID)
	if err != nil {
		return err
	}
	if _, err := p.people.PostMessage(ctx, token, to.Channel, to.Thread, slackFacts(facts)); err != nil {
		return fmt.Errorf("post the facts: %w", err)
	}

	return nil
}

// slackFacts lays facts out in Block Kit: a section for the text, one section
// of fields per ten fields of a group, a context line and the buttons.
func slackFacts(facts ChatFacts) slackclient.Message {
	var blocks []map[string]any
	if facts.Text != "" {
		blocks = append(blocks, map[string]any{"type": "section", "text": slackMarkdown(slackMarkup(facts.Text), slackSectionMax)})
	}
	for _, group := range facts.Groups {
		batches := inBatches(group.Fields, maxChatGroupFields)
		if len(batches) == 0 {
			// A group with no fields still gets its title.
			batches = [][]ChatField{nil}
		}
		for i, batch := range batches {
			section := map[string]any{"type": "section"}
			if i == 0 && group.Title != "" {
				section["text"] = slackMarkdown("*"+slackEscaper.Replace(group.Title)+"*", slackSectionMax)
			}
			var fields []map[string]any
			for _, field := range batch {
				fields = append(fields, slackMarkdown("*"+slackEscaper.Replace(field.Name)+"*\n"+slackMarkup(field.Value), slackFieldMax))
			}
			if len(fields) > 0 {
				section["fields"] = fields
			}
			blocks = append(blocks, section)
		}
	}
	if facts.Context != "" {
		blocks = append(blocks, map[string]any{"type": "context", "elements": []map[string]any{slackMarkdown(slackMarkup(facts.Context), slackSectionMax)}})
	}
	if len(facts.Buttons) > 0 {
		elements := make([]map[string]any, 0, len(facts.Buttons))
		for _, button := range facts.Buttons {
			elements = append(elements, slackFactButton(button))
		}
		blocks = append(blocks, map[string]any{"type": "actions", "elements": elements})
	}

	text := facts.Text
	if text == "" {
		text = slackFallback
	}

	return slackclient.Message{Text: text, Blocks: blocks}
}

func slackFactButton(button ChatFactButton) map[string]any {
	out := slackButton(button.Label)
	switch {
	case button.ApprovalID == "":
		out["url"] = button.URL
	case button.Approve:
		out["style"], out["action_id"], out["value"] = "primary", slackActionApprove, button.ApprovalID
	default:
		out["action_id"], out["value"] = slackActionDecline, button.ApprovalID
	}

	return out
}

func slackMarkdown(text string, limit int) map[string]any {
	return map[string]any{"type": "mrkdwn", "text": truncateRunes(text, limit)}
}

// slackMarkup writes a value for Slack's markup: the text between backticks
// stays inline code and every other character is shown as it is, so a name a
// person chose cannot mention anyone, link anywhere or format what follows.
func slackMarkup(text string) string {
	parts := strings.Split(text, "`")
	if len(parts)%2 == 0 {
		parts = []string{strings.ReplaceAll(text, "`", "")}
	}

	var out strings.Builder
	for i, part := range parts {
		part = slackEscaper.Replace(part)
		if i%2 == 1 {
			out.WriteString("`" + part + "`")

			continue
		}
		for _, r := range part {
			out.WriteRune(r)
			if r == '*' || r == '_' || r == '~' {
				out.WriteRune('\u200b')
			}
		}
	}

	return out.String()
}
