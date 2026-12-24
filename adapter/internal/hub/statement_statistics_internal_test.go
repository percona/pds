package hub

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/yaml"

	"github.com/percona/pds/adapter/internal/client/everest"
	"github.com/percona/pds/adapter/internal/engine"
	"github.com/percona/pds/adapter/internal/engine/oe"
)

// engineSettings reads the PostgreSQL settings document a manifest carries on
// its engine component, and reports whether it carries one.
func engineSettings(t *testing.T, body []byte) (map[string]any, bool) {
	t.Helper()

	var doc struct {
		Spec everest.InstanceSpec `json:"spec"`
	}
	require.NoError(t, yaml.Unmarshal(body, &doc))

	raw := doc.Spec.Components[everest.ComponentEngine].Parameters
	if len(raw) == 0 {
		return nil, false
	}

	var params struct {
		Configuration string `json:"configuration"`
	}
	require.NoError(t, yaml.Unmarshal(raw, &params))

	var settings map[string]any
	require.NoError(t, yaml.Unmarshal([]byte(params.Configuration), &settings))

	return settings, true
}

// TestInstanceYAMLLoadsStatementStatisticsOnANewPostgreSQLDatabase keeps
// pg_stat_statements loaded in every profile a PostgreSQL create can ask for.
func TestInstanceYAMLLoadsStatementStatisticsOnANewPostgreSQLDatabase(t *testing.T) {
	for _, profile := range []string{oe.ProfileDev, oe.ProfileStaging, oe.ProfileProd} {
		t.Run(profile, func(t *testing.T) {
			body, _, err := instanceYAML("orders", "pds", "spoke-a", oe.PostgreSQL, profile, environmentTargets{}, engine.ResourceOverrides{}, engine.Exposure{})
			require.NoError(t, err)

			settings, ok := engineSettings(t, body)
			require.True(t, ok, "the engine component carries no settings")
			assert.Equal(t, "pg_stat_statements", settings["shared_preload_libraries"])
		})
	}
}

// TestRestoredPostgreSQLDatabaseLoadsStatementStatistics covers the other way
// a database is born: a restore writes a new Instance.
func TestRestoredPostgreSQLDatabaseLoadsStatementStatistics(t *testing.T) {
	p, err := resolveProfile(oe.PostgreSQL, oe.ProfileDev, engine.ResourceOverrides{})
	require.NoError(t, err)

	body, _, err := buildInstanceYAML("orders-restored", "pds", "spoke-a", p, environmentTargets{}, "orders-backup", engine.Exposure{})
	require.NoError(t, err)

	settings, ok := engineSettings(t, body)
	require.True(t, ok)
	assert.Equal(t, "pg_stat_statements", settings["shared_preload_libraries"])
}

func TestInstanceYAMLLeavesMySQLWithoutEngineSettings(t *testing.T) {
	body, _, err := instanceYAML("orders", "pds", "spoke-a", oe.MySQL, oe.ProfileDev, environmentTargets{}, engine.ResourceOverrides{}, engine.Exposure{})
	require.NoError(t, err)

	_, ok := engineSettings(t, body)
	assert.False(t, ok)
}

// TestScaleLeavesAnExistingPostgreSQLDatabaseWithoutStatementStatistics scales
// a manifest written before statement statistics were turned on. The rewrite
// changes what the request names and gives the database no settings, which
// would restart it.
func TestScaleLeavesAnExistingPostgreSQLDatabaseWithoutStatementStatistics(t *testing.T) {
	existing := []byte(`apiVersion: core.openeverest.io/v1alpha1
kind: Instance
metadata:
  name: orders
  namespace: pds
spec:
  providerRef:
    name: provider-percona-postgresql
  components:
    engine:
      type: postgresql
      replicas: 1
      storage:
        size: 20Gi
    proxy:
      type: pgbouncer
      replicas: 1
`)
	memory := 4

	body, err := mutateInstanceYAML(existing, func(spec *everest.InstanceSpec, _ *everest.ObjectMeta) error {
		return applyScale(spec, engine.ScaleInput{MemoryGB: &memory})
	})
	require.NoError(t, err)

	_, ok := engineSettings(t, body)
	assert.False(t, ok)
}
