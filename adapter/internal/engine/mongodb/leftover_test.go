package mongodb_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/percona/pds/adapter/internal/engine/mongodb"
	"github.com/percona/pds/adapter/internal/engine/postgresql"
)

func TestLeftoverSecretsNameTheUsersAndEncryptionSecretsOfADatabase(t *testing.T) {
	got := mongodb.LeftoverSecrets("orders")

	assert.ElementsMatch(t, []string{
		mongodb.UsersSecretName("orders"),
		"internal-orders-users",
		"orders-mongodb-encryption-key",
	}, got)
}

func TestLeftoverSecretsAreAllNamedForTheDatabase(t *testing.T) {
	for _, name := range mongodb.LeftoverSecrets("orders") {
		assert.True(t, strings.Contains(name, "orders"), name)
	}
}

func TestLeftoverSecretsNeverNameAPostgreSQLSecret(t *testing.T) {
	for _, pg := range postgresql.LeftoverSecrets("orders") {
		assert.NotContains(t, mongodb.LeftoverSecrets("orders"), pg)
	}
}
