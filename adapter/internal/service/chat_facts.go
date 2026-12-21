package service

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/percona/pds/adapter/internal/engine"
)

// Copy of the facts a health or metrics answer ends with.
const (
	factsHealthContext = "Status, backups and alerts are read from PDS."
	factsNotChecked    = "Not checked"
	factsNotAvailable  = "Not available"
	factsNone          = "None yet"
)

// factsDatabase, factsAlerts and factsMetrics are the parts of the tools'
// results the fixed blocks read.
type factsDatabase struct {
	ID           string  `json:"id"`
	Name         string  `json:"name"`
	Engine       string  `json:"engine"`
	Environment  string  `json:"environment"`
	Status       string  `json:"status"`
	Members      int     `json:"members"`
	CPU          float64 `json:"cpu"`
	MemoryGB     float64 `json:"memoryGb"`
	StorageGB    float64 `json:"storageGb"`
	LastBackupAt string  `json:"lastBackupAt"`
}

type factsAlerts struct {
	DatabaseID  string `json:"databaseId"`
	Environment struct {
		State string `json:"state"`
	} `json:"environment"`
	Alerts []struct {
		Severity string `json:"severity"`
	} `json:"alerts"`
}

type factsMetrics struct {
	DatabaseID string `json:"databaseId"`
	Window     string `json:"window"`
	Pending    bool   `json:"pending"`
	Metrics    []struct {
		Kind    string  `json:"kind"`
		Unit    string  `json:"unit"`
		Pending bool    `json:"pending"`
		Current float64 `json:"current"`
		Min     float64 `json:"min"`
		Max     float64 `json:"max"`
		Trend   string  `json:"trend"`
	} `json:"metrics"`
}

// turnFacts collects what a turn's tools read about one database, so the facts
// that follow the answer come from the control plane and not from the model.
// It follows the database the turn read last.
type turnFacts struct {
	mu       sync.Mutex
	id       string
	database *factsDatabase
	alerts   *factsAlerts
	windows  map[string]factsMetrics
}

// hear takes the result of a tool call.
func (f *turnFacts) hear(tool, result string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	switch tool {
	case "get_database":
		var database factsDatabase
		if json.Unmarshal([]byte(result), &database) == nil && database.ID != "" {
			f.follow(database.ID)
			f.database = &database
		}
	case "get_database_alerts":
		var alerts factsAlerts
		if json.Unmarshal([]byte(result), &alerts) == nil && alerts.DatabaseID != "" {
			f.follow(alerts.DatabaseID)
			f.alerts = &alerts
		}
	case "get_metrics":
		var metrics factsMetrics
		if json.Unmarshal([]byte(result), &metrics) == nil && metrics.DatabaseID != "" {
			f.follow(metrics.DatabaseID)
			f.windows[metrics.Window] = metrics
		}
	}
}

// follow switches to another database and forgets what was read about the last.
func (f *turnFacts) follow(id string) {
	if f.id == id {
		return
	}
	f.id, f.database, f.alerts, f.windows = id, nil, nil, map[string]factsMetrics{}
}

func newTurnFacts() *turnFacts { return &turnFacts{windows: map[string]factsMetrics{}} }

// facts is the message to show after the answer, and false when the turn read
// nothing a health or metrics answer is made of.
func (f *turnFacts) facts(publicURL string) (ChatFacts, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.database == nil && len(f.windows) == 0 {
		return ChatFacts{}, false
	}

	var facts ChatFacts
	if f.database != nil {
		facts.Groups = append(facts.Groups, ChatFieldGroup{Fields: healthFields(*f.database, f.alerts)})
		facts.Context = factsHealthContext
	}
	for _, window := range []struct{ id, title string }{{"1h", "Last hour"}, {"24h", "Last 24 hours"}} {
		metrics, read := f.windows[window.id]
		switch {
		case !read:
		case metrics.Pending:
			facts.Text = "Metrics for " + f.name() + " are still being collected, so there are no numbers yet. Try again in a few minutes."
		default:
			facts.Groups = append(facts.Groups, ChatFieldGroup{Title: window.title, Fields: metricFields(metrics)})
		}
	}
	if path, ok := databasePath(f.id); ok {
		link := publicURL + path
		facts.Buttons = []ChatFactButton{{Label: "Open database", URL: link}, {Label: "View metrics", URL: link}}
	}

	return facts, true
}

// name is how the database is called: its name when it was read, and otherwise
// the last part of its id.
func (f *turnFacts) name() string {
	if f.database != nil && f.database.Name != "" {
		return plain(f.database.Name)
	}
	_, name, _ := strings.Cut(f.id, "/")
	_, name, _ = strings.Cut(name, ".")

	return plain(name)
}

func healthFields(d factsDatabase, alerts *factsAlerts) []ChatField {
	backup := factsNone
	if at, err := time.Parse(time.RFC3339, d.LastBackupAt); err == nil {
		backup = code(at.UTC().Format("2006-01-02 15:04 MST"))
	}

	return []ChatField{
		{Name: "Status", Value: statusLine(d.Status)},
		{Name: "Members", Value: code(strconv.Itoa(d.Members))},
		{Name: "Engine", Value: plain(d.Engine)},
		{Name: "Environment", Value: plain(d.Environment)},
		{Name: "Resources", Value: code(number(d.CPU)) + " CPU, " + code(number(d.MemoryGB)) + " GB memory"},
		{Name: "Storage", Value: code(number(d.StorageGB)) + " GB"},
		{Name: "Last backup", Value: backup},
		{Name: "Open alerts", Value: alertsLine(alerts)},
	}
}

func alertsLine(alerts *factsAlerts) string {
	switch {
	case alerts == nil:
		return factsNotChecked
	case len(alerts.Alerts) == 0 && alerts.Environment.State != "live":
		return factsNotAvailable
	}
	critical := 0
	for _, alert := range alerts.Alerts {
		if alert.Severity == "critical" {
			critical++
		}
	}
	line := code(strconv.Itoa(len(alerts.Alerts)))
	if critical > 0 {
		line += ", " + code(strconv.Itoa(critical)) + " critical"
	}

	return line
}

// statusLine is an emoji and a word, so the state never rests on color.
func statusLine(status string) string {
	word := strings.ReplaceAll(status, "_", " ")
	if word != "" {
		word = strings.ToUpper(word[:1]) + word[1:]
	}
	switch status {
	case engine.PhaseReady:
		return "✅ " + word
	case engine.PhaseFailed:
		return "❌ " + word
	default:
		return "⏳ " + plain(word)
	}
}

var metricNames = map[string]string{
	"cpu": "CPU", "memory": "Memory", "connections": "Connections", "replication-lag": "Replication lag", "disk": "Disk",
}

var trendWords = map[string]string{"up": "↑ rising", "down": "↓ falling", "steady": "→ steady"}

func metricFields(m factsMetrics) []ChatField {
	fields := make([]ChatField, 0, len(m.Metrics))
	for _, metric := range m.Metrics {
		name, known := metricNames[metric.Kind]
		if !known {
			name = plain(metric.Kind)
		}
		value := "No numbers yet"
		if !metric.Pending {
			trend, known := trendWords[metric.Trend]
			if !known {
				trend = "→ steady"
			}
			value = fmt.Sprintf("%s now, %s to %s, %s", code(number(metric.Current)+unit(metric.Unit)), code(number(metric.Min)), code(number(metric.Max)), trend)
		}
		fields = append(fields, ChatField{Name: name, Value: value})
	}

	return fields
}

// unit follows a number: a percent sign right after it, a word after a space.
func unit(unit string) string {
	switch unit {
	case "":
		return ""
	case "%":
		return "%"
	default:
		return " " + plain(unit)
	}
}

// number writes a value with at most two decimals.
func number(v float64) string {
	return strconv.FormatFloat(math.Round(v*100)/100, 'f', -1, 64)
}

// code marks a value as inline code.
func code(text string) string { return "`" + plain(text) + "`" }

// plain is text a database reported, without the backticks that would end or
// start inline code.
func plain(text string) string { return strings.ReplaceAll(text, "`", "") }
