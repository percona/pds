package agent_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/percona/pds/adapter/internal/agent"
	"github.com/percona/pds/adapter/internal/engine"
	"github.com/percona/pds/adapter/internal/hub"
	"github.com/percona/pds/adapter/internal/sixtainputs"
)

// diagnoseResult runs an agent that is handed one alert read of orders and
// returns the result it answers with.
func diagnoseResult(t *testing.T, instance engine.Instance, collector *fakeCollector, series func(context.Context, engine.Instance) (sixtainputs.Output, error)) hub.WorkResult {
	t.Helper()

	control := &sixtaHub{
		work: []hub.Work{{ID: "wrk_1", Kind: hub.WorkSixtaCollect, Database: "pds.orders", Read: sixtainputs.ReadDiagnose}},
		got:  make(chan struct{}, 1),
	}
	srv := httptest.NewServer(control)
	t.Cleanup(srv.Close)

	ctx, cancel := context.WithCancel(t.Context())
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		assert.NoError(t, agent.Run(ctx, agent.Options{
			HubURL: srv.URL, Environment: "spoke-a", Namespace: "pds", Interval: 20 * time.Millisecond,
			Databases: &listStub{instances: []engine.Instance{instance}}, Logger: silentLogger(),
			Sixta:       map[string]sixtainputs.Collector{"postgresql": collector},
			SixtaSeries: series,
		}))
	}()
	t.Cleanup(func() { cancel(); <-finished })

	require.Eventually(t, func() bool {
		_, at := resultFor(control.beats(t), "wrk_1")

		return at >= 0
	}, 10*time.Second, 10*time.Millisecond)
	result, _ := resultFor(control.beats(t), "wrk_1")

	return result
}

func seriesOutput(status sixtainputs.Status, text string) sixtainputs.Output {
	return sixtainputs.Output{Name: sixtainputs.OutputMetricSeries, Status: status, Text: text}
}

func TestAnAlertReadCollectsTheSeriesFromMonitoringAndNeverTouchesTheDatabase(t *testing.T) {
	collector := &fakeCollector{inputs: func(read sixtainputs.Read) *sixtainputs.Inputs {
		return &sixtainputs.Inputs{Engine: "postgresql", Read: read, Outputs: []sixtainputs.Output{}}
	}}
	var mu sync.Mutex
	var asked []string
	series := func(_ context.Context, item engine.Instance) (sixtainputs.Output, error) {
		mu.Lock()
		defer mu.Unlock()
		asked = append(asked, item.Namespace+"."+item.Name)

		return seriesOutput(sixtainputs.StatusOK, "time\tcpu_percent\n2026-12-09T09:00:00Z\t12.00\n"), nil
	}

	// A database that has published no connection yet can still be read: the alert
	// read needs nothing from it.
	result := diagnoseResult(t, postgresInstance(""), collector, series)

	assert.Empty(t, result.Error)
	require.NotNil(t, result.Inputs)
	assert.Equal(t, sixtainputs.ReadDiagnose, result.Inputs.Read)
	require.Len(t, result.Inputs.Outputs, 1)
	assert.Equal(t, sixtainputs.OutputMetricSeries, result.Inputs.Outputs[0].Name)
	assert.Equal(t, "time\tcpu_percent\n2026-12-09T09:00:00Z\t12.00\n", result.Inputs.Outputs[0].Text)
	mu.Lock()
	assert.Equal(t, []string{"pds.orders"}, asked[:1])
	mu.Unlock()
	collector.mu.Lock()
	assert.Equal(t, []string{""}, collector.connection[:1], "no connection string is read for an alert")
	collector.mu.Unlock()
}

func TestAnAlertReadOfAnEnvironmentWithNoMonitoringCollectsNoSeries(t *testing.T) {
	collector := &fakeCollector{inputs: func(read sixtainputs.Read) *sixtainputs.Inputs {
		return &sixtainputs.Inputs{Engine: "postgresql", Read: read, Outputs: []sixtainputs.Output{}}
	}}

	result := diagnoseResult(t, postgresInstance(""), collector, nil)

	assert.Empty(t, result.Error, "the symptom alone is still a read")
	require.NotNil(t, result.Inputs)
	assert.Empty(t, result.Inputs.Outputs)
}

func TestAnAlertReadWhoseSeriesCouldNotBeReadSaysSoAndIsStillAnswered(t *testing.T) {
	collector := &fakeCollector{inputs: func(read sixtainputs.Read) *sixtainputs.Inputs {
		return &sixtainputs.Inputs{Engine: "postgresql", Read: read, Outputs: []sixtainputs.Output{}}
	}}
	series := func(context.Context, engine.Instance) (sixtainputs.Output, error) {
		return sixtainputs.Output{
			Name: sixtainputs.OutputMetricSeries, Status: sixtainputs.StatusError, Reason: "Monitoring could not be read.",
		}, errors.New("monitoring answered 500")
	}

	result := diagnoseResult(t, postgresInstance(""), collector, series)

	assert.Empty(t, result.Error)
	require.NotNil(t, result.Inputs)
	require.Len(t, result.Inputs.Outputs, 1)
	assert.Equal(t, sixtainputs.StatusError, result.Inputs.Outputs[0].Status)
	assert.Equal(t, "Monitoring could not be read.", result.Inputs.Outputs[0].Reason)
	assert.Empty(t, result.Inputs.Outputs[0].Text)
}

func TestOtherReadsDoNotAskMonitoringForSeries(t *testing.T) {
	uri := "postgres://postgres:" + sixtaPassword + "@orders-primary:5432/postgres"
	var asked atomic.Bool
	series := func(context.Context, engine.Instance) (sixtainputs.Output, error) {
		asked.Store(true)

		return sixtainputs.Output{}, nil
	}
	control := &sixtaHub{
		work: []hub.Work{{ID: "wrk_1", Kind: hub.WorkSixtaCollect, Database: "pds.orders", Read: sixtainputs.ReadHealth}},
		got:  make(chan struct{}, 1),
	}
	srv := httptest.NewServer(control)
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithCancel(t.Context())
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		assert.NoError(t, agent.Run(ctx, agent.Options{
			HubURL: srv.URL, Environment: "spoke-a", Namespace: "pds", Interval: 20 * time.Millisecond,
			Databases: &listStub{instances: []engine.Instance{postgresInstance(uri)}}, Logger: silentLogger(),
			Sixta: map[string]sixtainputs.Collector{"postgresql": &fakeCollector{}}, SixtaSeries: series,
		}))
	}()
	t.Cleanup(func() { cancel(); <-finished })

	require.Eventually(t, func() bool {
		_, at := resultFor(control.beats(t), "wrk_1")

		return at >= 0
	}, 10*time.Second, 10*time.Millisecond)

	assert.False(t, asked.Load())
}
