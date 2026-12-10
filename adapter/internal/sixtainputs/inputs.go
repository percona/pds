// Package sixtainputs collects what Sixta reads from a database: fixed
// read-only queries, run inside the environment, whose named outputs travel to
// the control plane as one envelope. The control plane, not the agent, calls
// Sixta with them. One Collector exists per engine and every collector answers
// in the same envelope, so what the control plane stores and forwards does not
// depend on the engine.
package sixtainputs

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// Read is why inputs are collected, and so which outputs a collector returns.
type Read string

const (
	// ReadHealth is the check on a new, scaled or restored database: its
	// settings and its transaction ID age.
	ReadHealth Read = "health"
	// ReadDigest is the daily read of a busy database: settings, table
	// statistics, statement statistics and the catalog's definitions.
	ReadDigest Read = "digest"
	// ReadDiagnose is the read at an alert. Its inputs are metric series from
	// monitoring, not queries, so a collector selects nothing from the
	// database for it.
	ReadDiagnose Read = "diagnose"
)

// Valid reports whether r is a read a collector knows.
func (r Read) Valid() bool {
	return r == ReadHealth || r == ReadDigest || r == ReadDiagnose
}

// Names of the outputs an envelope carries. A name says what the text holds,
// whatever engine produced it; an engine uses the names it has.
const (
	OutputSettings         = "settings"
	OutputTransactionIDAge = "transaction_id_age"
	OutputTableStats       = "table_stats"
	OutputStatementStats   = "statement_stats"
	OutputCatalogDDL       = "catalog_ddl"
	// OutputInnoDBStatus is MySQL's counterpart of the transaction ID age: the
	// history list length and the storage engine's memory, log and file sections.
	OutputInnoDBStatus = "innodb_status"
	// OutputMetricSeries is the hour of monitoring series an alert read sends,
	// one row a minute. The agent reads it from monitoring, not from the database.
	OutputMetricSeries = "metric_series"
	// OutputSymptom is what an alert read is about. The control plane writes it,
	// never an agent.
	OutputSymptom = "symptom"
)

// Status says what became of one output.
type Status string

const (
	// StatusOK means the output was collected. Its text may be empty.
	StatusOK Status = "ok"
	// StatusUnavailable means the database does not have what the output reads,
	// such as the statement statistics extension. Reason says what is missing.
	StatusUnavailable Status = "unavailable"
	// StatusError means the query for this output failed. Reason holds a fixed
	// sentence and an error code, never text from the database.
	StatusError Status = "error"
)

// Output is one named result of a fixed query set.
type Output struct {
	Name   string `json:"name"`
	Status Status `json:"status"`
	// Text is tabular: a header row, then one row per line, columns separated by
	// a tab. A value never holds a tab or a line break.
	Text string `json:"text,omitempty"`
	// Reason says why a status is not ok.
	Reason string `json:"reason,omitempty"`
	// Truncated means rows were dropped to keep the output within its cap.
	Truncated bool `json:"truncated,omitempty"`
}

// Sizing is what a database was given: its member count and, per member, its
// CPU cores and memory. Zero means the control plane does not know.
type Sizing struct {
	Members  int
	CPUCores float64
	MemoryGB float64
}

// Inputs is the envelope every collector returns, and what the agent puts on a
// work result. Nothing outside Outputs is read from the database.
type Inputs struct {
	Engine  string    `json:"engine"`
	Read    Read      `json:"read"`
	At      time.Time `json:"at"`
	Outputs []Output  `json:"outputs"`
	// Sizing is filled in by the control plane from the database's spec, after
	// the envelope arrives. It is never read from the wire, so an agent cannot
	// say what a database is sized at.
	Sizing Sizing `json:"-"`
}

// Collector runs one engine's fixed queries against one database.
type Collector interface {
	// Collect returns the inputs of a read. connection is the database's
	// connection string and carries its admin password: it is never logged,
	// returned or put in an error. An error means nothing was collected and its
	// text is safe to report. A query that fails or a feature the database lacks
	// is an Output status, not an error.
	Collect(ctx context.Context, connection string, read Read) (*Inputs, error)
}

// collect is every collector's Collect: it refuses an unknown read, opens a
// session only when the read has steps, and runs each step in order. A read with
// no steps opens no connection.
func collect(ctx context.Context, engine string, open func(ctx context.Context, connection string) (session, error),
	connection string, read Read, steps []step) (*Inputs, error) {
	if !read.Valid() {
		return nil, fmt.Errorf("sixta read %q is not one of health, digest or diagnose", read)
	}
	in := &Inputs{Engine: engine, Read: read, At: time.Now().UTC(), Outputs: []Output{}}
	if len(steps) == 0 {
		return in, nil
	}

	s, err := open(ctx, connection)
	if err != nil {
		return nil, connectError(err)
	}
	defer s.close(ctx)

	for _, step := range steps {
		out, err := step(ctx, s)
		if err != nil {
			return nil, err
		}
		in.Outputs = append(in.Outputs, out)
	}
	in.Cap()

	return in, nil
}

// The caps keep a result inside the heartbeat's body, which instances and alerts
// share.
const (
	// MaxOutputBytes is the most one output's text may hold.
	MaxOutputBytes = 192 << 10
	// MaxInputsBytes is the most all outputs' text together may hold.
	MaxInputsBytes = 256 << 10
)

// Cap drops rows from the end of each output until it is within MaxOutputBytes,
// and from later outputs until all of them are within MaxInputsBytes, and marks
// each output it cut. Outputs are cut at a row boundary, so a row is whole or
// absent.
func (in *Inputs) Cap() {
	remaining := MaxInputsBytes
	for i := range in.Outputs {
		out := &in.Outputs[i]
		text, cut := truncateRows(out.Text, min(MaxOutputBytes, remaining))
		if cut {
			out.Text = text
			out.Truncated = true
		}
		remaining -= len(out.Text)
	}
}

// Halve keeps the first half of each output's rows, for the one retry Sixta's
// payload limit earns. An output with a single row is left whole: there is no
// smaller read to send.
func (in *Inputs) Halve() {
	for i := range in.Outputs {
		out := &in.Outputs[i]
		if text, cut := truncateRows(out.Text, len(out.Text)/2); cut && text != "" {
			out.Text = text
			out.Truncated = true
		}
	}
}

// truncateRows keeps whole lines of text up to limit bytes.
func truncateRows(text string, limit int) (string, bool) {
	if len(text) <= limit {
		return text, false
	}
	kept := text[:limit]
	end := strings.LastIndexByte(kept, '\n')
	if end < 0 {
		return "", true
	}

	return kept[:end+1], true
}
