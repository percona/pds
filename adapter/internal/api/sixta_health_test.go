package api_test

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/percona/pds/adapter/internal/engine"
	"github.com/percona/pds/adapter/internal/hub"
	"github.com/percona/pds/adapter/internal/sixtainputs"
)

// phaseBeat is a heartbeat that lists the named databases at the named phases,
// each of the size a dev profile gives.
func phaseBeat(phases map[string]string) map[string]any {
	instances := []map[string]any{}
	for name, phase := range phases {
		instances = append(instances, map[string]any{
			"name": name, "namespace": "pds", "engine": "postgresql",
			"status": map[string]any{"phase": phase},
			"sizing": map[string]any{"members": 1, "cpuCores": 1, "memoryGB": 2, "storageGB": 20},
		})
	}

	return map[string]any{
		"instances": instances,
		"backups":   []map[string]any{{"id": "orders-ok", "instance": "orders", "status": "succeeded"}},
	}
}

// collections are the health reads a beat hands the agent.
func collections(reply hub.HeartbeatReply) []string {
	var out []string
	for _, item := range reply.Work {
		if item.Kind == hub.WorkSixtaCollect {
			out = append(out, item.Database+" "+string(item.Read))
		}
	}

	return out
}

// settle is a beat that says nothing new, so the work queued by the last one is
// handed out.
func (h *sixtaReadsHTTP) settle(t *testing.T, phases map[string]string) []string {
	t.Helper()

	return collections(h.beat(t, phaseBeat(phases)))
}

func (h *sixtaReadsHTTP) post(t *testing.T, path, body string) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set(testTeamHeader, strconv.Itoa(int(readsTeamA)))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.srv.ServeHTTP(rec, req)

	return rec
}

func TestADatabaseCreatedThroughTheRouteIsReadOnceItIsReady(t *testing.T) {
	h := newSixtaReadsHTTP(t, sixtaOn)
	h.beat(t, phaseBeat(nil))

	created := h.post(t, "/api/databases", `{"name":"orders","engine":"postgresql","profile":"dev","environment":"spoke-a"}`)
	require.Equal(t, http.StatusCreated, created.Code, created.Body.String())

	assert.Empty(t, h.settle(t, map[string]string{"orders": engine.PhaseProvisioning}))
	assert.Empty(t, h.settle(t, map[string]string{"orders": engine.PhaseInitializing}))
	assert.Empty(t, h.settle(t, map[string]string{"orders": engine.PhaseReady}), "the read is queued by this beat and handed out by the next")
	assert.Equal(t, []string{"pds.orders " + string(sixtainputs.ReadHealth)}, h.settle(t, map[string]string{"orders": engine.PhaseReady}))
	assert.Empty(t, h.settle(t, map[string]string{"orders": engine.PhaseReady}), "once")
}

func TestAScaleThroughTheRouteIsReadWhenTheDatabaseIsReadyAgain(t *testing.T) {
	h := newSixtaReadsHTTP(t, sixtaOn)
	h.beat(t, phaseBeat(map[string]string{"orders": engine.PhaseReady}))

	scaled := h.post(t, "/api/databases/spoke-a/pds.orders/scale", `{"cpu":2}`)
	require.Equal(t, http.StatusOK, scaled.Code, scaled.Body.String())

	assert.Empty(t, h.settle(t, map[string]string{"orders": engine.PhaseReady}))
	assert.Empty(t, h.settle(t, map[string]string{"orders": engine.PhaseUpdating}))
	assert.Empty(t, h.settle(t, map[string]string{"orders": engine.PhaseReady}))
	assert.Equal(t, []string{"pds.orders " + string(sixtainputs.ReadHealth)}, h.settle(t, map[string]string{"orders": engine.PhaseReady}))
}

func TestARestoreThroughTheRouteReadsTheNewDatabaseAndNotTheSource(t *testing.T) {
	h := newSixtaReadsHTTP(t, sixtaOn)
	h.beat(t, phaseBeat(map[string]string{"orders": engine.PhaseReady}))

	restored := h.post(t, "/api/databases/spoke-a/pds.orders/restore", `{"backupId":"orders-ok","name":"orders-r1"}`)
	require.Equal(t, http.StatusAccepted, restored.Code, restored.Body.String())

	assert.Empty(t, h.settle(t, map[string]string{"orders": engine.PhaseReady, "orders-r1": engine.PhaseProvisioning}))
	assert.Empty(t, h.settle(t, map[string]string{"orders": engine.PhaseReady, "orders-r1": engine.PhaseReady}))
	assert.Equal(t, []string{"pds.orders-r1 " + string(sixtainputs.ReadHealth)},
		h.settle(t, map[string]string{"orders": engine.PhaseReady, "orders-r1": engine.PhaseReady}))
}

func TestARefusedChangeThroughTheRouteIsNotRead(t *testing.T) {
	h := newSixtaReadsHTTP(t, sixtaOn)
	h.beat(t, phaseBeat(map[string]string{"orders": engine.PhaseReady}))

	refused := h.post(t, "/api/databases/spoke-a/pds.orders/scale", `{"cpu":100000}`)
	require.GreaterOrEqual(t, refused.Code, http.StatusBadRequest, refused.Body.String())

	h.settle(t, map[string]string{"orders": engine.PhaseUpdating})
	h.settle(t, map[string]string{"orders": engine.PhaseReady})
	assert.Empty(t, h.settle(t, map[string]string{"orders": engine.PhaseReady}))
}

func TestADatabaseThatTurnsReadyWithoutAChangeThroughPDSIsNotRead(t *testing.T) {
	h := newSixtaReadsHTTP(t, sixtaOn)
	h.beat(t, phaseBeat(map[string]string{"orders": engine.PhaseReady}))

	// A member restarts, the operator reconciles, and the control plane sees the
	// database leave and come back to ready more than once.
	for range 2 {
		h.settle(t, map[string]string{"orders": engine.PhaseUpdating})
		h.settle(t, map[string]string{"orders": engine.PhaseReady})
		assert.Empty(t, h.settle(t, map[string]string{"orders": engine.PhaseReady}))
	}
}

func TestNoHealthCheckIsQueuedWhileThePreviewIsOff(t *testing.T) {
	h := newSixtaReadsHTTP(t, nil)
	h.beat(t, phaseBeat(nil))
	require.Equal(t, http.StatusCreated, h.post(t, "/api/databases",
		`{"name":"orders","engine":"postgresql","profile":"dev","environment":"spoke-a"}`).Code)

	h.settle(t, map[string]string{"orders": engine.PhaseInitializing})
	h.settle(t, map[string]string{"orders": engine.PhaseReady})

	assert.Empty(t, h.settle(t, map[string]string{"orders": engine.PhaseReady}))
}
