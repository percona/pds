package service_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/percona/pds/adapter/internal/client/sixta/sixtatest"
	"github.com/percona/pds/adapter/internal/hub"
	"github.com/percona/pds/adapter/internal/service"
	"github.com/percona/pds/adapter/internal/sixtainputs"
)

// The whole read, as the control plane makes it: the plan's call reaches the fake
// Connect with the Organization's token, the event in its metadata and the
// arguments, and the answer is kept as the database's health read.
func TestAHealthReadCallsConnectWithTheHealthPlanAndKeepsTheAnswer(t *testing.T) {
	w := newReadsWorld(t)
	pipeline := service.NewSixtaReads(w.svc, w.reads, nil, service.SixtaReadsOptions{
		Calls: map[sixtainputs.Read]service.SixtaCalls{sixtainputs.ReadHealth: service.SixtaHealthCalls},
	})
	w.fake.OnTool("sixta_health_check", func(sixtatest.Call) sixtatest.Reply {
		return answer(day(9), "One thing stands out.", "warning", finding("shared_buffers_low", "warning"))
	})

	err := pipeline.Record(w.ctx, hub.SixtaCollection{DatabaseID: readsDatabase, Read: sixtainputs.ReadHealth, Inputs: postgresHealth()})

	require.NoError(t, err)
	calls := w.fake.Calls()
	require.Len(t, calls, 1)
	assert.Equal(t, w.token, calls[0].Token)
	assert.Equal(t, map[string]string{"event": "health", "environment": "spoke-a", "database": readsDatabase}, calls[0].Meta)
	assert.Equal(t, "16.4", calls[0].Arguments["version"])
	assert.EqualValues(t, 8, calls[0].Arguments["ram_gb"])
	assert.EqualValues(t, 2, calls[0].Arguments["cpu_cores"])
	assert.Equal(t, "mixed", calls[0].Arguments["workload"])
	assert.EqualValues(t, 48213, calls[0].Arguments["transaction_id_age"])
	assert.Equal(t, postgresSettingsText, calls[0].Arguments["settings"])

	got, err := pipeline.Latest(w.ctx, readsDatabase)
	require.NoError(t, err)
	require.Len(t, got.Reads, 1)
	assert.Equal(t, service.SixtaKindHealth, got.Reads[0].Kind)
	assert.Equal(t, "shared_buffers_low", got.Findings[0].ID)
}
