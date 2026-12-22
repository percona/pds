package agent_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/percona/pds/adapter/internal/agent"
	"github.com/percona/pds/adapter/internal/platform"
)

func xlargeNode() platform.NodeCapacity {
	return platform.NodeCapacity{
		InstanceType: "m6i.xlarge", Region: "eu-west-1",
		AllocatableCPUMillis: 3920, AllocatableMemoryBytes: 14 << 30,
		RequestedCPUMillis: 1200, RequestedMemoryBytes: 3 << 30,
	}
}

// beats runs the agent against a fake hub that takes every heartbeat, and
// returns the raw bodies of the first n once they have arrived.
func beats(t *testing.T, opts agent.Options, n int) [][]byte {
	t.Helper()
	bodies := make(chan []byte, n)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		select {
		case bodies <- body:
		default:
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(srv.Close)

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	opts.HubURL = srv.URL
	opts.Environment = "spoke-a"
	opts.Namespace = "pds"
	opts.Interval = 5 * time.Millisecond
	go func() { _ = agent.Run(ctx, opts) }()

	out := make([][]byte, 0, n)
	for len(out) < n {
		select {
		case body := <-bodies:
			out = append(out, body)
		case <-time.After(5 * time.Second):
			t.Fatalf("the agent posted %d of %d heartbeats", len(out), n)
		}
	}

	return out
}

type capacityBeat struct {
	Capacity *struct {
		At    time.Time               `json:"at"`
		Nodes []platform.NodeCapacity `json:"nodes"`
	} `json:"capacity"`
}

func capacityOf(t *testing.T, body []byte) *capacityBeat {
	t.Helper()
	var beat capacityBeat
	require.NoError(t, json.Unmarshal(body, &beat))

	return &beat
}

func TestBeatCarriesTheNodeCapacityTheAgentReads(t *testing.T) {
	body := firstBeat(t, agent.Options{
		Capacity: func(context.Context) ([]platform.NodeCapacity, error) {
			return []platform.NodeCapacity{xlargeNode(), {AllocatableCPUMillis: 8000}}, nil
		},
	})

	got := capacityOf(t, body).Capacity

	require.NotNil(t, got)
	assert.WithinDuration(t, time.Now(), got.At, time.Minute)
	assert.Equal(t, []platform.NodeCapacity{xlargeNode(), {AllocatableCPUMillis: 8000}}, got.Nodes)
}

func TestBeatOfAnAgentWithNoCapacityReaderLeavesTheFieldOut(t *testing.T) {
	body := firstBeat(t, agent.Options{})

	var raw map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(body, &raw))
	assert.NotContains(t, raw, "capacity", "an absent field is how an older agent reads, and the control plane treats it as unknown")
}

func TestBeatOfAnEnvironmentWithNoNodesCarriesAnEmptyList(t *testing.T) {
	body := firstBeat(t, agent.Options{
		Capacity: func(context.Context) ([]platform.NodeCapacity, error) { return []platform.NodeCapacity{}, nil },
	})

	var raw struct {
		Capacity struct {
			Nodes []platform.NodeCapacity `json:"nodes"`
		} `json:"capacity"`
	}
	require.NoError(t, json.Unmarshal(body, &raw))
	assert.NotNil(t, raw.Capacity.Nodes)
	assert.Empty(t, raw.Capacity.Nodes)
}

func TestBeatLeavesCapacityOutWhenTheNodesCannotBeRead(t *testing.T) {
	body := firstBeat(t, agent.Options{
		Capacity: func(context.Context) ([]platform.NodeCapacity, error) {
			return nil, errors.New("nodes is forbidden")
		},
	})

	assert.Nil(t, capacityOf(t, body).Capacity)
}

func TestBeatKeepsSendingTheLastReportWhenALaterReadFails(t *testing.T) {
	var reads atomic.Int32
	bodies := beats(t, agent.Options{
		CapacityEvery: time.Nanosecond,
		Capacity: func(context.Context) ([]platform.NodeCapacity, error) {
			if reads.Add(1) == 1 {
				return []platform.NodeCapacity{xlargeNode()}, nil
			}

			return nil, errors.New("the API server is busy")
		},
	}, 3)

	first := capacityOf(t, bodies[0]).Capacity
	require.NotNil(t, first)
	for _, body := range bodies[1:] {
		again := capacityOf(t, body).Capacity
		require.NotNil(t, again, "a failed read does not turn a known capacity back into unknown")
		assert.Equal(t, first.At, again.At, "the report keeps the time it was read, so a reader can tell how old it is")
		assert.Equal(t, first.Nodes, again.Nodes)
	}
	assert.GreaterOrEqual(t, reads.Load(), int32(2))
}

func TestAgentReadsNodesOncePerIntervalNotOncePerBeat(t *testing.T) {
	var reads atomic.Int32
	bodies := beats(t, agent.Options{
		Capacity: func(context.Context) ([]platform.NodeCapacity, error) {
			reads.Add(1)

			return []platform.NodeCapacity{xlargeNode()}, nil
		},
	}, 4)

	assert.Equal(t, int32(1), reads.Load())
	first := capacityOf(t, bodies[0]).Capacity
	require.NotNil(t, first)
	for _, body := range bodies[1:] {
		assert.Equal(t, first, capacityOf(t, body).Capacity, "beats between reads repeat the report")
	}
}

func TestAnEnvironmentTooBigToReportLeavesCapacityUnknown(t *testing.T) {
	nodes := make([]platform.NodeCapacity, 251)
	body := firstBeat(t, agent.Options{
		Capacity: func(context.Context) ([]platform.NodeCapacity, error) { return nodes, nil },
	})

	assert.Nil(t, capacityOf(t, body).Capacity, "a report that large could push the beat past the control plane's size limit")
}
