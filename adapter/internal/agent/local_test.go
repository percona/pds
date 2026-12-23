package agent_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/percona/pds/adapter/internal/agent"
)

func TestTheBeatSaysWhetherTheEnvironmentIsLocal(t *testing.T) {
	for name, local := range map[string]bool{"local": true, "not local": false} {
		t.Run(name, func(t *testing.T) {
			var beat map[string]any
			require.NoError(t, json.Unmarshal(beats(t, agent.Options{Local: local}, 1)[0], &beat))

			if local {
				assert.Equal(t, true, beat["local"])
			} else {
				assert.NotContains(t, beat, "local")
			}
		})
	}
}
