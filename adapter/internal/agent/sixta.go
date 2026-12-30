package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"time"

	"github.com/percona/pds/adapter/internal/engine"
	"github.com/percona/pds/adapter/internal/hub"
	"github.com/percona/pds/adapter/internal/sixtainputs"
)

const (
	// sixtaTimeout bounds one collection, and sixtaBudget bounds the beat's
	// collections together, so a slow database delays the heartbeat by no more
	// than the budget. Items past the budget stay in flight on the hub and are
	// handed out again.
	sixtaTimeout = 25 * time.Second
	sixtaBudget  = 30 * time.Second

	// maxBeatBytes is the most a beat's body may hold with inputs on it. The hub
	// refuses a body over 1 MiB, and the margin leaves room for the fields the
	// agent adds after the size is measured.
	maxBeatBytes = 1<<20 - 64<<10
)

// isSixtaWork says whether an item is a collection, which runs without the
// database service's own operations.
func isSixtaWork(item hub.Work) bool { return item.Kind == hub.WorkSixtaCollect }

// runSixtaWork runs collections and reports on each. A collection that fails is
// an error on its own result: it never fails the beat, and nothing it says
// carries the credential it used.
func runSixtaWork(ctx context.Context, opts Options, items []hub.Work) []hub.WorkResult {
	results := make([]hub.WorkResult, 0, len(items))
	deadline := time.Now().Add(sixtaBudget)
	for _, item := range items {
		remain := time.Until(deadline)
		if remain <= 0 {
			break
		}
		itemCtx, cancel := context.WithTimeout(ctx, min(sixtaTimeout, remain))
		inputs, secret, err := collectSixta(itemCtx, opts, item)
		cancel()

		result := hub.WorkResult{ID: item.ID, Inputs: inputs}
		if err != nil {
			reason := redact(redact(err.Error(), secret.uri), secret.password)
			opts.Logger.WarnContext(ctx, "sixta collection failed",
				slog.String("database", item.Database), slog.String("read", string(item.Read)), slog.String("err", reason))
			result.Error = reason
		}
		results = append(results, result)
	}

	return results
}

// credential is what a collection used to reach the database, kept only so it
// can be taken out of an error before the error is reported.
type credential struct {
	uri, password string
}

// collectSixta finds the database, the collector for its engine and the
// connection the operator published, and runs the read.
func collectSixta(ctx context.Context, opts Options, item hub.Work) (*sixtainputs.Inputs, credential, error) {
	if opts.Databases == nil {
		return nil, credential{}, errors.New("this agent cannot read databases")
	}
	instances, err := opts.Databases.List(ctx)
	if err != nil {
		return nil, credential{}, fmt.Errorf("the databases of this environment could not be listed: %w", err)
	}
	var found *engine.Instance
	for i := range instances {
		if instances[i].Namespace+"."+instances[i].Name == item.Database {
			found = &instances[i]

			break
		}
	}
	if found == nil {
		return nil, credential{}, fmt.Errorf("database %s was not found in this environment", item.Database)
	}
	collector, ok := opts.Sixta[found.Engine]
	if !ok {
		return nil, credential{}, fmt.Errorf("sixta reads are not collected from %s databases", found.Engine)
	}

	// An alert read takes its series from monitoring and nothing from the
	// database, so it neither needs nor reads the connection.
	var uri string
	if item.Read != sixtainputs.ReadDiagnose {
		if found.Connection == nil || found.Connection.URI == "" {
			return nil, credential{}, fmt.Errorf("database %s has no connection yet", item.Database)
		}
		uri = found.Connection.URI
	}
	used := credential{uri: uri}
	if parsed, err := url.Parse(uri); err == nil && parsed.User != nil {
		used.password, _ = parsed.User.Password()
	}
	inputs, err := collector.Collect(ctx, uri, item.Read)
	if err != nil {
		return nil, used, err
	}
	if item.Read == sixtainputs.ReadDiagnose && opts.SixtaSeries != nil {
		inputs.Outputs = append(inputs.Outputs, readSeries(ctx, opts, *found))
		inputs.Cap()
	}

	return inputs, used, nil
}

// readSeries asks monitoring for the series of an alert read. The output says
// whether monitoring could be read, and a failure is logged, so the read goes on
// without the series.
func readSeries(ctx context.Context, opts Options, item engine.Instance) sixtainputs.Output {
	out, err := opts.SixtaSeries(ctx, item)
	if err != nil {
		opts.Logger.WarnContext(ctx, "sixta series read failed", slog.String("database", item.Name), slog.String("err", err.Error()))
	}

	return out
}

// hasInputs says whether any result carries Sixta inputs.
func hasInputs(results []hub.WorkResult) bool {
	for _, result := range results {
		if result.Inputs != nil {
			return true
		}
	}

	return false
}

// tooLarge is what a result says when its inputs alone cannot ride any beat. The
// hub lets go of an item that has an error, so it is not handed out again.
const tooLarge = "the collected inputs were too large to send"

// fitResults splits results into those that ride this beat and those that wait
// for the next. base is the beat with no results on it. A result that carries
// inputs is sent only while the whole body stays within maxBeatBytes, and the
// others, which are a line each, always ride. A result that would not fit an
// otherwise empty beat never will, so it rides as an error without its inputs
// rather than being held for ever.
func fitResults(base hub.Heartbeat, results []hub.WorkResult) (send, held []hub.WorkResult) {
	base.Results = nil
	baseBody, err := json.Marshal(base)
	if err != nil {
		// A beat that cannot be measured is sent as it was, and fails the same
		// way it would have.
		return results, nil
	}
	used := len(baseBody)
	for _, result := range results {
		body, err := json.Marshal(result)
		if err != nil {
			send = append(send, result)

			continue
		}
		if result.Inputs != nil && len(baseBody)+len(body)+1 > maxBeatBytes {
			send = append(send, hub.WorkResult{ID: result.ID, Error: tooLarge})

			continue
		}
		if result.Inputs != nil && used+len(body)+1 > maxBeatBytes {
			held = append(held, result)

			continue
		}
		used += len(body) + 1
		send = append(send, result)
	}

	return send, held
}

// withoutRepeats keeps the first result of each item. The hub hands an item out
// again while it waits for the answer, so a result held for a later beat can be
// collected a second time.
func withoutRepeats(results []hub.WorkResult) []hub.WorkResult {
	seen := make(map[string]struct{}, len(results))
	out := results[:0:0]
	for _, result := range results {
		if _, repeated := seen[result.ID]; repeated {
			continue
		}
		seen[result.ID] = struct{}{}
		out = append(out, result)
	}

	return out
}
