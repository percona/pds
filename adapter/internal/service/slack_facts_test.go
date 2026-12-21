package service_test

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/percona/pds/adapter/internal/service"
)

var factsTarget = service.ChatTarget{WorkspaceID: "T0ACME", UserID: "U1", Channel: "D1", Thread: "1.1"}

// blocksOf is the Block Kit JSON the one message posted carries.
func blocksOf(t *testing.T, messenger *fakeSlackMessenger) string {
	t.Helper()

	require.Len(t, messenger.sent, 1)
	assert.Equal(t, "chat.postMessage", messenger.sent[0].method)
	assert.Equal(t, "1.1", messenger.sent[0].fields["thread"])
	raw, err := json.Marshal(messenger.sent[0].fields["blocks"])
	require.NoError(t, err)

	return string(raw)
}

func TestSlackShowsFactsAsFieldSectionsAContextLineAndLinkButtons(t *testing.T) {
	platform, messenger := slackSender(t)

	require.NoError(t, platform.Show(t.Context(), factsTarget, service.ChatFacts{
		Groups: []service.ChatFieldGroup{{Fields: []service.ChatField{
			{Name: "Status", Value: "✅ Ready"},
			{Name: "Members", Value: "`3`"},
		}}},
		Context: "From PDS",
		Buttons: []service.ChatFactButton{{Label: "Open database", URL: "https://pds.example/databases/a/b"}},
	}))

	assert.JSONEq(t, `[
	  {"type":"section","fields":[
	    {"type":"mrkdwn","text":"*Status*\n✅ Ready"},
	    {"type":"mrkdwn","text":"*Members*\n`+"`3`"+`"}
	  ]},
	  {"type":"context","elements":[{"type":"mrkdwn","text":"From PDS"}]},
	  {"type":"actions","elements":[
	    {"type":"button","text":{"type":"plain_text","text":"Open database"},"url":"https://pds.example/databases/a/b"}
	  ]}
	]`, blocksOf(t, messenger))
}

func TestSlackShowsAGroupTitleTextAndAnApprovalButton(t *testing.T) {
	platform, messenger := slackSender(t)

	require.NoError(t, platform.Show(t.Context(), factsTarget, service.ChatFacts{
		Text:    "Metrics for orders-dev are still being collected.",
		Groups:  []service.ChatFieldGroup{{Title: "Last hour", Fields: []service.ChatField{{Name: "CPU", Value: "`0.4`"}}}},
		Buttons: []service.ChatFactButton{{Label: "Approve", ApprovalID: "ap1", Approve: true}, {Label: "Decline", ApprovalID: "ap1"}},
	}))

	assert.JSONEq(t, `[
	  {"type":"section","text":{"type":"mrkdwn","text":"Metrics for orders-dev are still being collected."}},
	  {"type":"section","text":{"type":"mrkdwn","text":"*Last hour*"},"fields":[{"type":"mrkdwn","text":"*CPU*\n`+"`0.4`"+`"}]},
	  {"type":"actions","elements":[
	    {"type":"button","style":"primary","text":{"type":"plain_text","text":"Approve"},"action_id":"pds_approve","value":"ap1"},
	    {"type":"button","text":{"type":"plain_text","text":"Decline"},"action_id":"pds_decline","value":"ap1"}
	  ]}
	]`, blocksOf(t, messenger))
}

func TestSlackSplitsAGroupOverTenFieldsIntoSections(t *testing.T) {
	platform, messenger := slackSender(t)
	var fields []service.ChatField
	for i := range 12 {
		fields = append(fields, service.ChatField{Name: fmt.Sprintf("F%d", i), Value: "v"})
	}

	require.NoError(t, platform.Show(t.Context(), factsTarget, service.ChatFacts{Groups: []service.ChatFieldGroup{{Fields: fields}}}))

	blocks := asJSONList(t, messenger.sent[0].fields["blocks"])
	require.Len(t, blocks, 2)
	assert.Len(t, blocks[0]["fields"], 10)
	assert.Len(t, blocks[1]["fields"], 2)
}

func TestSlackKeepsWhatADatabaseReportedFromBecomingMarkupOrMentions(t *testing.T) {
	platform, messenger := slackSender(t)

	require.NoError(t, platform.Show(t.Context(), factsTarget, service.ChatFacts{Groups: []service.ChatFieldGroup{{Fields: []service.ChatField{
		{Name: "Environment", Value: "<!here> *bold* & <@U2>"},
	}}}}))

	raw := blocksOf(t, messenger)
	assert.NotContains(t, raw, "<!here>")
	assert.NotContains(t, raw, "<@U2>")
	assert.Contains(t, raw, `\u0026lt;!here\u0026gt;`)
	assert.NotContains(t, raw, "*bold*")
}

func asJSONList(t *testing.T, v any) []map[string]any {
	t.Helper()

	raw, err := json.Marshal(v)
	require.NoError(t, err)
	var out []map[string]any
	require.NoError(t, json.Unmarshal(raw, &out))

	return out
}
