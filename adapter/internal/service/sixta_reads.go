package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/percona/pds/adapter/internal/auth"
	"github.com/percona/pds/adapter/internal/client/sixta"
	"github.com/percona/pds/adapter/internal/hub"
	"github.com/percona/pds/adapter/internal/log"
	"github.com/percona/pds/adapter/internal/sixtainputs"
	"github.com/percona/pds/adapter/internal/store"
)

// The kinds of read Sixta makes, which is what a database keeps one latest read
// of. Each is asked for by one sixtainputs.Read.
const (
	SixtaKindHealth = "health"
	SixtaKindDigest = "digest"
	SixtaKindAlert  = "alert"
)

// sixtaEvent is how a read shows to the customer: the kind it is kept under and
// the name its History line gives it.
type sixtaEvent struct {
	kind  string
	label string
}

var sixtaEvents = map[sixtainputs.Read]sixtaEvent{
	sixtainputs.ReadHealth:   {SixtaKindHealth, "health check"},
	sixtainputs.ReadDigest:   {SixtaKindDigest, "daily read"},
	sixtainputs.ReadDiagnose: {SixtaKindAlert, "alert read"},
}

// sixtaReadTimeout bounds one read, which may be several calls to Sixta.
const sixtaReadTimeout = 5 * time.Minute

// sixtaConcurrentReads bounds the reads running at once, so a burst of finished
// collections does not become a burst of calls to Sixta.
const sixtaConcurrentReads = 4

// sixtaQueuedReads bounds the collections held while they wait for a read slot,
// each of which can hold 256 KiB of inputs. A collection that arrives when this
// many are held is dropped and logged, and its read is made on the next event.
const sixtaQueuedReads = 64

// SixtaCalls turns the inputs a read collected into the Connect calls that read
// them. Each read the control plane makes provides one: it names the tools and
// the arguments, and the pipeline sends them, stores what comes back and keeps
// the History line. A plan is called again with fewer rows when Sixta refuses
// the payload as too large, so it must read from the inputs it is given. Meta
// need not be set: the pipeline adds the event and the database. A plan that
// returns no calls says the inputs hold nothing worth a read, such as a quiet
// database: nothing is sent, stored or logged.
type SixtaCalls func(in *sixtainputs.Inputs) []sixta.ToolCall

// SixtaCaller is the Sixta service as the pipeline uses it. *Sixta is the
// implementation: it holds the Organization token, so nothing here sees it.
type SixtaCaller interface {
	Enabled(ctx context.Context, organization uint) (bool, error)
	CallTool(ctx context.Context, organization uint, call sixta.ToolCall) (*sixta.Result, error)
}

// SixtaReadStore keeps the latest read of each database and kind.
type SixtaReadStore interface {
	Save(ctx context.Context, row store.SixtaRead) error
	Get(ctx context.Context, team uint, databaseID, kind string) (store.SixtaRead, error)
	List(ctx context.Context, team uint, databaseID string) ([]store.SixtaRead, error)
	DeleteDatabases(ctx context.Context, team uint, databaseIDs []string) error
	TeamOrganization(ctx context.Context, team uint) (uint, error)
}

// SixtaReadsOptions configures the pipeline.
type SixtaReadsOptions struct {
	// Calls is the plan of each read the control plane makes. A read with no plan
	// is neither queued nor stored.
	Calls map[sixtainputs.Read]SixtaCalls
	// Enabled says whether the technical preview is on. Nil means it is.
	Enabled func(ctx context.Context) bool
	// Now is the clock. Nil means time.Now.
	Now func() time.Time
}

// SixtaReads is the pipeline every Sixta read goes through: it asks an
// environment's agent for inputs, calls Sixta Connect with what the agent
// collected, keeps the latest read of each database and kind, writes a History
// line and serves what it kept. It holds no inputs: they live as long as the
// call that sends them.
type SixtaReads struct {
	connect SixtaCaller
	reads   SixtaReadStore
	history *Activity
	opts    SixtaReadsOptions
	slots   chan struct{}
	// held counts the collections that are running or waiting for a slot.
	held chan struct{}
}

// NewSixtaReads returns the pipeline. history is where each read's line goes,
// and may be nil.
func NewSixtaReads(connect SixtaCaller, reads SixtaReadStore, history *Activity, opts SixtaReadsOptions) *SixtaReads {
	if opts.Now == nil {
		opts.Now = time.Now
	}

	return &SixtaReads{
		connect: connect, reads: reads, history: history, opts: opts,
		slots: make(chan struct{}, sixtaConcurrentReads), held: make(chan struct{}, sixtaQueuedReads),
	}
}

func (r *SixtaReads) previewOn(ctx context.Context) bool {
	return r.opts.Enabled == nil || r.opts.Enabled(ctx)
}

// Watching says whether alert reads are on for the Team in ctx: the preview is
// on, the read has a plan, and the Organization's connection is enabled. Nothing
// about alerts is worth remembering when it is false.
func (r *SixtaReads) Watching(ctx context.Context) bool {
	if r == nil || !r.previewOn(ctx) || r.opts.Calls[sixtainputs.ReadDiagnose] == nil {
		return false
	}
	organization, err := r.organization(ctx)
	if err != nil {
		return false
	}
	enabled, err := r.connect.Enabled(ctx, organization)

	return err == nil && enabled
}

// QueueCollect asks the agent of a database's environment to collect the inputs
// of a read, and reports whether it did. It queues nothing, and says so with
// false and no error, when the preview is off, the Organization's connection is
// not enabled, the read has no plan, or the database is not PostgreSQL or MySQL.
// ctx names the Team the database belongs to. The finished collection comes back
// on a heartbeat and is stored by Collected.
func (r *SixtaReads) QueueCollect(ctx context.Context, h *hub.Service, databaseID string, read sixtainputs.Read) (bool, error) {
	if r == nil || h == nil || !r.previewOn(ctx) || r.opts.Calls[read] == nil {
		return false, nil
	}

	organization, err := r.organization(ctx)
	if err != nil {
		return false, err
	}
	if enabled, err := r.connect.Enabled(ctx, organization); err != nil || !enabled {
		return false, err
	}

	instance, err := h.Get(ctx, databaseID)
	if err != nil {
		return false, err
	}
	if instance.Engine != sixtainputs.EnginePostgreSQL && instance.Engine != sixtainputs.EngineMySQL {
		return false, nil
	}

	return true, h.QueueSixtaCollect(databaseID, read)
}

func (r *SixtaReads) organization(ctx context.Context) (uint, error) {
	team, ok := auth.TeamFromContext(ctx)
	if !ok {
		return 0, errSixtaNoTeam
	}

	return r.reads.TeamOrganization(ctx, team)
}

var errSixtaNoTeam = errors.New("a sixta read belongs to a team, and the request names none")

// Collected stores the reads of collections the agent finished, without making
// the heartbeat that carried them wait for Sixta. A read that cannot be made is
// skipped until the next event and logged, never shown. ctx names the Team the
// environment belongs to.
func (r *SixtaReads) Collected(ctx context.Context, collections []hub.SixtaCollection) {
	if r == nil {
		return
	}

	for _, c := range collections {
		select {
		case r.held <- struct{}{}:
		default:
			log.FromContext(ctx).Warn("a sixta read was dropped because too many were waiting for Sixta",
				"database", c.DatabaseID, "read", string(c.Read))

			continue
		}

		go func() {
			defer func() { <-r.held }()
			readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sixtaReadTimeout)
			defer cancel()

			select {
			case r.slots <- struct{}{}:
				defer func() { <-r.slots }()
			case <-readCtx.Done():
				log.FromContext(readCtx).Warn("a sixta read was dropped after waiting too long for Sixta",
					"database", c.DatabaseID, "read", string(c.Read))

				return
			}

			if err := r.Record(readCtx, c); err != nil {
				log.FromContext(readCtx).Warn("a sixta read was skipped",
					"database", c.DatabaseID, "read", string(c.Read), "error", err)
			}
		}()
	}
}

// Record makes one read: it calls Sixta with the collection's inputs as the
// Organization that owns the Team in ctx, and on success replaces the latest
// read of that database and kind and writes one History line. On any failure
// nothing is stored, so the last findings stay. A refused token has already
// disabled the connection and deleted the reads by the time it returns.
func (r *SixtaReads) Record(ctx context.Context, c hub.SixtaCollection) error {
	if r == nil {
		return ErrSixtaUnavailable
	}
	if !r.previewOn(ctx) {
		return ErrSixtaNotEnabled
	}

	team, ok := auth.TeamFromContext(ctx)
	if !ok {
		return errSixtaNoTeam
	}
	event, known := sixtaEvents[c.Read]
	plan := r.opts.Calls[c.Read]
	if !known || plan == nil || c.Inputs == nil {
		return fmt.Errorf("there is no sixta plan for the %q read", c.Read)
	}
	environment, _, _, err := hub.SplitID(c.DatabaseID)
	if err != nil {
		return err
	}
	organization, err := r.reads.TeamOrganization(ctx, team)
	if err != nil {
		return err
	}

	meta := map[string]string{"event": event.kind, "environment": environment, "database": c.DatabaseID}
	answer, err := r.ask(ctx, organization, plan, c.Inputs, meta)
	if errors.Is(err, errSixtaNothingToRead) {
		return nil
	}
	if err != nil {
		return err
	}

	row, err := r.row(ctx, team, organization, c.DatabaseID, event.kind, answer)
	if err != nil {
		return err
	}
	if err := r.reads.Save(ctx, row); err != nil {
		return err
	}
	r.recordLine(ctx, c.DatabaseID, environment, event, row)

	return nil
}

// ask runs the plan's calls and merges what they answer. Sixta refusing the
// payload as too large earns one more try of the whole plan with half the rows.
func (r *SixtaReads) ask(
	ctx context.Context, organization uint, plan SixtaCalls, inputs *sixtainputs.Inputs, meta map[string]string,
) (sixtaAnswer, error) {
	for attempt := 0; ; attempt++ {
		answer, err := r.callAll(ctx, organization, plan(inputs), meta, attempt == 0)
		if errors.Is(err, sixta.ErrTooLarge) && attempt == 0 {
			inputs.Halve()

			continue
		}

		return answer, err
	}
}

// callAll makes every call of a plan. A call the tool itself refuses is logged
// and left out, and the read keeps what the other calls answered: one refused
// call does not cost a digest its other findings. The read fails only when no
// call answered, or on an answer about the whole organization (a refused token,
// a pause, a rate limit, an outage), which the next call would get too. While
// halving is still to come, a payload Sixta calls too large fails the read so
// the whole plan is tried again with fewer rows.
func (r *SixtaReads) callAll(
	ctx context.Context, organization uint, calls []sixta.ToolCall, meta map[string]string, halveTooLarge bool,
) (sixtaAnswer, error) {
	if len(calls) == 0 {
		return sixtaAnswer{}, errSixtaNothingToRead
	}

	var answer sixtaAnswer
	var refused error
	answered := 0
	for _, call := range calls {
		call.Meta = mergeMeta(call.Meta, meta)

		result, err := r.connect.CallTool(ctx, organization, call)
		switch {
		case err == nil:
			answer.add(result)
			answered++
		case halveTooLarge && errors.Is(err, sixta.ErrTooLarge):
			return sixtaAnswer{}, err
		case sixta.IsToolError(err):
			log.FromContext(ctx).Warn("sixta refused one call of a read, the others are kept", "tool", call.Name, "error", err)
			if refused == nil {
				refused = err
			}
		default:
			return sixtaAnswer{}, err
		}
	}
	if answered == 0 {
		return sixtaAnswer{}, refused
	}

	return answer, nil
}

// errSixtaNothingToRead is what a plan with no calls comes to: the read is
// skipped until the next event.
var errSixtaNothingToRead = errors.New("the sixta plan made no calls")

func mergeMeta(planned, ours map[string]string) map[string]string {
	out := make(map[string]string, len(planned)+len(ours))
	for k, v := range planned {
		out[k] = v
	}
	for k, v := range ours {
		out[k] = v
	}

	return out
}

// sixtaAnswer is what all the calls of one read said, as one read.
type sixtaAnswer struct {
	reports  []string
	findings []sixta.Finding
	severity string
	engine   string
	readAt   time.Time
	// allowance is the last one a call reported.
	allowance *sixta.Allowance
}

func (a *sixtaAnswer) add(result *sixta.Result) {
	if result == nil {
		return
	}
	if text := strings.TrimSpace(result.Report); text != "" {
		a.reports = append(a.reports, text)
	}
	a.findings = append(a.findings, result.Findings...)
	if sixtaSeverityRank(result.Severity) > sixtaSeverityRank(a.severity) || a.severity == "" {
		a.severity = result.Severity
	}
	if a.engine == "" {
		a.engine = result.Engine
	}
	if result.ReadAt.After(a.readAt) {
		a.readAt = result.ReadAt
	}
	if result.Allowance != nil {
		a.allowance = result.Allowance
	}
}

// row builds the read to keep: Sixta's answer, and for each finding the time it
// was first seen. A finding that was in the last read of this kind keeps the time
// it had; one that was not starts now.
func (r *SixtaReads) row(ctx context.Context, team, organization uint, databaseID, kind string, a sixtaAnswer) (store.SixtaRead, error) {
	readAt := a.readAt
	if readAt.IsZero() {
		readAt = r.opts.Now().UTC()
	}

	earlier := map[string]time.Time{}
	previous, err := r.reads.Get(ctx, team, databaseID, kind)
	switch {
	case err == nil:
		// A row that cannot be read starts every finding again.
		_ = json.Unmarshal([]byte(previous.FirstSeen), &earlier)
	case !errors.Is(err, store.ErrSixtaReadNotFound):
		return store.SixtaRead{}, err
	}

	seen := make(map[string]time.Time, len(a.findings))
	for _, f := range a.findings {
		if f.ID == "" {
			continue
		}
		if at, ok := earlier[f.ID]; ok {
			seen[f.ID] = at
		} else {
			seen[f.ID] = readAt
		}
	}

	findings, err := json.Marshal(nonNil(a.findings))
	if err != nil {
		return store.SixtaRead{}, fmt.Errorf("keep the sixta findings: %w", err)
	}
	firstSeen, err := json.Marshal(seen)
	if err != nil {
		return store.SixtaRead{}, fmt.Errorf("keep when the sixta findings were first seen: %w", err)
	}

	row := store.SixtaRead{
		TeamID: team, OrganizationID: organization, DatabaseID: databaseID, Kind: kind, Engine: a.engine,
		Severity: a.severity, FindingCount: len(a.findings), ReadAt: readAt, Report: strings.Join(a.reports, "\n\n"),
		Findings: string(findings), FirstSeen: string(firstSeen),
	}
	if al := a.allowance; al != nil && al.Synthesis == sixta.SynthesisExhausted {
		row.WithoutSynthesis, row.TalkToSixtaURL = true, al.TalkToSixtaURL
		if !al.ResetsAt.IsZero() {
			resets := al.ResetsAt.UTC()
			row.ResumesAt = &resets
		}
	}

	return row, nil
}

func nonNil(findings []sixta.Finding) []sixta.Finding {
	if findings == nil {
		return []sixta.Finding{}
	}

	return findings
}

// recordLine writes the one History line of a read. The read is already kept, so
// a line that cannot be written is logged.
func (r *SixtaReads) recordLine(ctx context.Context, databaseID, environment string, event sixtaEvent, row store.SixtaRead) {
	book := r.history.Book()
	if book == nil {
		return
	}

	entry := HistoryEntry{
		DatabaseID: databaseID, Environment: environment, Kind: HistorySixta, At: r.opts.Now().UTC(), Actor: ActorSystem,
		Outcome: OutcomeSucceeded, Detail: sixtaLine(event.label, row.FindingCount, row.Severity),
	}
	if err := book.RecordEntry(ctx, entry); err != nil {
		log.FromContext(ctx).Warn("the history line of a sixta read was not written", "database", databaseID, "error", err)
	}
}

// sixtaLine is the History line of a read, such as "Sixta: daily read, 3
// findings (warning)". Severity is Sixta's own word and is shown only when it is
// one the console knows.
func sixtaLine(label string, count int, severity string) string {
	line := "Sixta: " + label + ", "
	switch count {
	case 0:
		return line + "no findings"
	case 1:
		line += "1 finding"
	default:
		line += fmt.Sprintf("%d findings", count)
	}
	if sixtaSeverityRank(severity) > 0 {
		line += " (" + severity + ")"
	}

	return line
}

// sixtaSeverityRank orders Sixta's severities. A word it does not know ranks
// below the ones it does.
func sixtaSeverityRank(severity string) int {
	switch severity {
	case "critical":
		return 3
	case "warning":
		return 2
	case "info":
		return 1
	}

	return 0
}

// SixtaDatabaseReads is what Sixta last found on one database.
type SixtaDatabaseReads struct {
	// Findings are the latest findings of every kind of read, worst first, each
	// once.
	Findings []SixtaFinding `json:"findings"`
	// Reads are the latest read of each kind, with its report.
	Reads []SixtaReadSummary `json:"reads"`
}

// SixtaFinding is one thing Sixta noticed.
type SixtaFinding struct {
	ID string `json:"id"`
	// Kind is the read it came from: health, digest or alert.
	Kind           string `json:"kind"`
	Title          string `json:"title"`
	Severity       string `json:"severity"`
	Detail         string `json:"detail"`
	Recommendation string `json:"recommendation"`
	// Object is the table, index or setting the finding is about.
	Object string `json:"object,omitempty"`
	// SQL is an index statement to copy. Empty for a setting.
	SQL string `json:"sql,omitempty"`
	// FirstSeen is the read that first showed this finding, as long as every
	// read since has shown it too.
	FirstSeen time.Time `json:"firstSeen"`
	ReadAt    time.Time `json:"readAt"`
}

// SixtaReadSummary is the latest read of one kind.
type SixtaReadSummary struct {
	Kind         string    `json:"kind"`
	Engine       string    `json:"engine,omitempty"`
	Severity     string    `json:"severity,omitempty"`
	FindingCount int       `json:"findingCount"`
	ReadAt       time.Time `json:"readAt"`
	Report       string    `json:"report"`
	// Synthesis is false when Sixta had no full reads left, so the read gave its
	// findings without the written report. ResumesAt and TalkToSixtaURL then say
	// when full reads resume and where to ask for more.
	Synthesis      bool       `json:"synthesis"`
	ResumesAt      *time.Time `json:"resumesAt,omitempty"`
	TalkToSixtaURL string     `json:"talkToSixtaUrl,omitempty"`
}

// Latest returns what Sixta last found on a database of the Team in ctx. A
// database with no reads, or whose reads another Team holds, has none.
func (r *SixtaReads) Latest(ctx context.Context, databaseID string) (SixtaDatabaseReads, error) {
	if r == nil {
		return SixtaDatabaseReads{}, ErrSixtaUnavailable
	}
	team, ok := auth.TeamFromContext(ctx)
	if !ok {
		return SixtaDatabaseReads{}, errSixtaNoTeam
	}

	rows, err := r.reads.List(ctx, team, databaseID)
	if err != nil {
		return SixtaDatabaseReads{}, err
	}
	// The newest read of a repeated finding speaks for it.
	slices.SortStableFunc(rows, func(a, b store.SixtaRead) int { return b.ReadAt.Compare(a.ReadAt) })

	out := SixtaDatabaseReads{Findings: []SixtaFinding{}, Reads: []SixtaReadSummary{}}
	at := map[string]int{}
	for _, row := range rows {
		out.Reads = append(out.Reads, sixtaSummary(row))

		var findings []sixta.Finding
		var seen map[string]time.Time
		// A row that cannot be read has no findings to show. The report still does.
		_ = json.Unmarshal([]byte(row.Findings), &findings)
		_ = json.Unmarshal([]byte(row.FirstSeen), &seen)

		for _, f := range findings {
			first, ok := seen[f.ID]
			if !ok {
				first = row.ReadAt
			}
			if i, repeated := at[f.ID]; repeated && f.ID != "" {
				if first.Before(out.Findings[i].FirstSeen) {
					out.Findings[i].FirstSeen = first
				}

				continue
			}
			at[f.ID] = len(out.Findings)
			out.Findings = append(out.Findings, SixtaFinding{
				ID: f.ID, Kind: row.Kind, Title: f.Title, Severity: f.Severity, Detail: f.Detail,
				Recommendation: f.Recommendation, Object: f.Object, SQL: f.SQL, FirstSeen: first, ReadAt: row.ReadAt,
			})
		}
	}

	slices.SortStableFunc(out.Findings, func(a, b SixtaFinding) int {
		if c := sixtaSeverityRank(b.Severity) - sixtaSeverityRank(a.Severity); c != 0 {
			return c
		}
		if c := a.FirstSeen.Compare(b.FirstSeen); c != 0 {
			return c
		}

		return strings.Compare(a.ID, b.ID)
	})
	slices.SortStableFunc(out.Reads, func(a, b SixtaReadSummary) int { return strings.Compare(a.Kind, b.Kind) })

	return out, nil
}

func sixtaSummary(row store.SixtaRead) SixtaReadSummary {
	return SixtaReadSummary{
		Kind: row.Kind, Engine: row.Engine, Severity: row.Severity, FindingCount: row.FindingCount, ReadAt: row.ReadAt,
		Report: row.Report, Synthesis: !row.WithoutSynthesis, ResumesAt: row.ResumesAt, TalkToSixtaURL: row.TalkToSixtaURL,
	}
}

// Forget deletes the Team's reads of databases that are gone. History lines are
// the database's history and stay with it.
func (r *SixtaReads) Forget(ctx context.Context, databaseIDs []string) error {
	if r == nil || len(databaseIDs) == 0 {
		return nil
	}
	team, ok := auth.TeamFromContext(ctx)
	if !ok {
		return errSixtaNoTeam
	}

	return r.reads.DeleteDatabases(ctx, team, databaseIDs)
}
