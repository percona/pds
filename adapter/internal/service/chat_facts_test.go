package service_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/percona/pds/adapter/internal/service"
)

// metricsWindows answers the metrics route with a body per window and leaves
// every other route to the fixtures.
type metricsWindows struct {
	next    http.Handler
	windows map[string]any
}

func (m metricsWindows) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/api/databases/"+ordersID+"/metrics" {
		m.next.ServeHTTP(w, r)

		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(m.windows[r.URL.Query().Get("window")])
}

func metricsBody(window string, pending bool, current, low, high float64, trend string) map[string]any {
	return map[string]any{
		"databaseId": ordersID, "window": window, "start": "2026-09-08T11:00:00Z", "end": "2026-09-08T12:00:00Z",
		"stepSeconds": 60, "pending": pending,
		"metrics": []any{
			map[string]any{"kind": "cpu", "unit": "cores", "pending": pending, "current": current, "min": low, "max": high, "average": 0.5, "trend": trend},
			map[string]any{"kind": "memory", "unit": "%", "pending": pending, "current": 61.5, "min": 60, "max": 70, "average": 65, "trend": "up"},
		},
	}
}

func healthAPI(alerts ...any) *toolAPI {
	api := newToolAPI()
	database := ordersDatabase("")
	database["lastBackupAt"] = "2026-09-08T10:30:00Z"
	api.routes["/api/databases/"+ordersID] = ok(database)
	api.routes["/api/databases/"+ordersID+"/alerts"] = ok(map[string]any{
		"databaseId":  ordersID,
		"environment": map[string]any{"name": "spoke-a", "state": "live", "total": len(alerts), "shown": len(alerts)},
		"alerts":      append([]any{}, alerts...),
	})

	return api
}

func firing(severity string) map[string]any {
	return map[string]any{"id": "a" + severity, "environment": "spoke-a", "databaseId": ordersID, "rule": "cpu_high", "severity": severity, "summary": "CPU is high", "startsAt": "2026-09-08T11:00:00Z"}
}

func values(group service.ChatFieldGroup) [][2]string {
	var out [][2]string
	for _, f := range group.Fields {
		out = append(out, [2]string{f.Name, f.Value})
	}

	return out
}

var openAndMetrics = []service.ChatFactButton{
	{Label: "Open database", URL: "https://pds.example/databases/spoke-a/pds.orders-dev"},
	{Label: "View metrics", URL: "https://pds.example/databases/spoke-a/pds.orders-dev"},
}

func TestAHealthAnswerEndsWithFieldsBuiltFromTheToolResults(t *testing.T) {
	w := newTurnWorldOver(t, healthAPI(firing("critical"), firing("warning")),
		streamRound{response: toolUse("1", "get_database", `{"id":"`+ordersID+`"}`)},
		streamRound{response: toolUse("2", "get_database_alerts", `{"id":"`+ordersID+`"}`)},
		streamRound{deltas: []string{"orders-dev is fine. "}, response: endTurn("orders-dev is fine. ")})

	w.say("how is orders-dev?", thread)

	shown := w.platform.shown()
	require.Len(t, shown, 1)
	require.Len(t, shown[0].Groups, 1)
	assert.Equal(t, [][2]string{
		{"Status", "✅ Ready"},
		{"Members", "`1`"},
		{"Engine", "mysql"},
		{"Environment", "spoke-a"},
		{"Resources", "`1` CPU, `2` GB memory"},
		{"Storage", "`20` GB"},
		{"Last backup", "`2026-09-08 10:30 UTC`"},
		{"Open alerts", "`2`, `1` critical"},
	}, values(shown[0].Groups[0]))
	assert.Equal(t, openAndMetrics, shown[0].Buttons)
	assert.Empty(t, shown[0].Text)
	assert.Equal(t, "orders-dev is fine.", w.platform.opened()[0].text()[:len("orders-dev is fine.")], "the model's text still streams first")
}

func TestAHealthAnswerWithNoAlertsReadSaysNoneWereChecked(t *testing.T) {
	w := newTurnWorldOver(t, healthAPI(),
		streamRound{response: toolUse("1", "get_database", `{"id":"`+ordersID+`"}`)},
		streamRound{deltas: []string{"fine. "}, response: endTurn("fine. ")})

	w.say("how is orders-dev?", thread)

	shown := w.platform.shown()
	require.Len(t, shown, 1)
	got := values(shown[0].Groups[0])
	assert.Equal(t, [2]string{"Open alerts", "Not checked"}, got[len(got)-1])
	assert.Equal(t, [2]string{"Last backup", "`2026-09-08 10:30 UTC`"}, got[len(got)-2])
}

func TestAMetricsAnswerHasOneGroupPerWindowWithNowLowToHighAndTrend(t *testing.T) {
	api := metricsWindows{next: newToolAPI(), windows: map[string]any{
		"1h":  metricsBody("1h", false, 0.4, 0.1, 0.9, "steady"),
		"24h": metricsBody("24h", false, 0.7, 0.2, 1.5, "down"),
	}}
	w := newTurnWorldOver(t, api,
		streamRound{response: toolUse("1", "get_metrics", `{"id":"`+ordersID+`","window":"1h"}`)},
		streamRound{response: toolUse("2", "get_metrics", `{"id":"`+ordersID+`","window":"24h"}`)},
		streamRound{deltas: []string{"cpu is calm. "}, response: endTurn("cpu is calm. ")})

	w.say("show metrics for orders-dev", thread)

	shown := w.platform.shown()
	require.Len(t, shown, 1)
	require.Len(t, shown[0].Groups, 2)
	assert.Equal(t, "Last hour", shown[0].Groups[0].Title)
	assert.Equal(t, [][2]string{
		{"CPU", "`0.4 cores` now, `0.1` to `0.9`, → steady"},
		{"Memory", "`61.5%` now, `60` to `70`, ↑ rising"},
	}, values(shown[0].Groups[0]))
	assert.Equal(t, "Last 24 hours", shown[0].Groups[1].Title)
	assert.Equal(t, [2]string{"CPU", "`0.7 cores` now, `0.2` to `1.5`, ↓ falling"}, values(shown[0].Groups[1])[0])
	assert.Equal(t, openAndMetrics, shown[0].Buttons)
}

func TestPendingMetricsAreNeverShownAsZeros(t *testing.T) {
	api := metricsWindows{next: newToolAPI(), windows: map[string]any{"1h": metricsBody("1h", true, 0, 0, 0, "steady")}}
	w := newTurnWorldOver(t, api,
		streamRound{response: toolUse("1", "get_metrics", `{"id":"`+ordersID+`","window":"1h"}`)},
		streamRound{deltas: []string{"nothing yet. "}, response: endTurn("nothing yet. ")})

	w.say("show metrics", thread)

	shown := w.platform.shown()
	require.Len(t, shown, 1)
	assert.Equal(t, "Metrics for orders-dev are still being collected, so there are no numbers yet. Try again in a few minutes.", shown[0].Text)
	assert.Empty(t, shown[0].Groups)
}

func TestAnAnswerThatReadNothingAboutADatabaseHasNoFacts(t *testing.T) {
	w := newTurnWorld(t,
		streamRound{response: toolUse("1", "list_databases", `{}`)},
		streamRound{deltas: []string{"one database. "}, response: endTurn("one database. ")})

	w.say("what do I have?", thread)

	assert.Empty(t, w.platform.shown())
}

func TestAFailedToolReadAddsNoFacts(t *testing.T) {
	w := newTurnWorld(t,
		streamRound{response: toolUse("1", "get_database", `{"id":"spoke-a/pds.missing"}`)},
		streamRound{deltas: []string{"not found. "}, response: endTurn("not found. ")})

	w.say("how is missing?", thread)

	assert.Empty(t, w.platform.shown())
}

func TestFactsLeaveWithoutACredentialAForeignLinkOrAForeignButton(t *testing.T) {
	platform := &fakeChatPlatform{}
	out := service.NewChatOutbound(platform, "https://pds.example")

	require.NoError(t, out.Show(t.Context(), askedIn, service.ChatFacts{
		Text:   "see https://evil.example/x and <!channel>",
		Groups: []service.ChatFieldGroup{{Fields: []service.ChatField{{Name: "Environment", Value: "token=sk-ant-api03-abcdefghijklmnopqrstuvwxyz"}}}},
		Buttons: []service.ChatFactButton{
			{Label: "Open database", URL: "https://pds.example/databases/a/b"},
			{Label: "Elsewhere", URL: "https://evil.example/"},
			{Label: "Approve", ApprovalID: "ap1", Approve: true},
		},
	}))

	shown := platform.shown()
	require.Len(t, shown, 1)
	assert.Equal(t, "see evil.example/x and ", shown[0].Text)
	assert.NotContains(t, shown[0].Groups[0].Fields[0].Value, "sk-ant")
	assert.Equal(t, []service.ChatFactButton{
		{Label: "Open database", URL: "https://pds.example/databases/a/b"},
		{Label: "Approve", ApprovalID: "ap1", Approve: true},
	}, shown[0].Buttons)
}
