package service

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/percona/pds/adapter/internal/hub"
)

func TestTheWatcherKeepsAtMostAThousandAlertsOfAnEnvironmentAndTheNewestOnes(t *testing.T) {
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	watcher := NewSixtaAlerts(nil, nil, func() time.Time { return now })
	key := sixtaEnvironment{team: 1, name: "spoke-a"}
	items := make([]hub.HeartbeatAlert, 0, 5000)
	for i := range 5000 {
		items = append(items, hub.HeartbeatAlert{
			Fingerprint: fmt.Sprintf("fp-%d", i), Rule: "r", StartsAt: now.Add(-time.Duration(i+1) * time.Second),
		})
	}

	watcher.due(key, &hub.HeartbeatAlerts{Total: len(items), Items: items}, now)

	assert.Len(t, watcher.environments[key].alerts, sixtaAlertsKept)
	_, newest := watcher.environments[key].alerts[sixtaAlertKey{fingerprint: "fp-0", startsAt: items[0].StartsAt.UnixNano()}]
	_, oldest := watcher.environments[key].alerts[sixtaAlertKey{fingerprint: "fp-4999", startsAt: items[4999].StartsAt.UnixNano()}]
	assert.True(t, newest)
	assert.False(t, oldest, "the oldest are the ones dropped")

	watcher.due(key, &hub.HeartbeatAlerts{Total: 0, Items: nil}, now)
	assert.Empty(t, watcher.environments[key].alerts, "what is no longer in the list is forgotten")
}

func TestTheWatcherForgetsTheDatabasesItReadOnceTheirCooldownIsOver(t *testing.T) {
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	watcher := NewSixtaAlerts(nil, nil, func() time.Time { return now })
	for i := range 50 {
		watcher.markRead(1, fmt.Sprintf("spoke-a/pds.db%d", i), now)
	}
	assert.Len(t, watcher.lastRead, 50)

	watcher.markRead(1, "spoke-a/pds.last", now.Add(sixtaAlertCooldown))

	assert.Len(t, watcher.lastRead, 1, "the others were past their cooldown")
}
