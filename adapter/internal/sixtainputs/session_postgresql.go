package sixtainputs

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// The limits of the collector's own session. They bound what a read can cost a
// database that is also serving its application.
const (
	connectTimeout = 10 * time.Second
	// statementTimeoutMillis cancels any one statement the database runs for the
	// collector.
	statementTimeoutMillis = "10000"
	lockTimeoutMillis      = "2000"
)

// pgSession is a session over one connection.
type pgSession struct {
	conn *pgx.Conn
}

// openPostgreSQL connects with the database's own admin credentials, in a
// session that is read-only by default. The session's parameters are set after
// the connection string is read, so a string cannot loosen them. Statements
// also run in READ ONLY transactions, so a pooler that drops startup parameters
// still cannot let a write through.
func openPostgreSQL(ctx context.Context, connection string) (session, error) {
	cfg, err := pgx.ParseConfig(connection)
	if err != nil {
		return nil, errBadConnection
	}
	cfg.ConnectTimeout = connectTimeout
	// The simple protocol sends each statement as text with no prepared
	// statement, which is what a pooler in transaction mode accepts.
	cfg.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
	cfg.RuntimeParams["default_transaction_read_only"] = "on"
	cfg.RuntimeParams["statement_timeout"] = statementTimeoutMillis
	cfg.RuntimeParams["lock_timeout"] = lockTimeoutMillis
	cfg.RuntimeParams["idle_in_transaction_session_timeout"] = statementTimeoutMillis
	cfg.RuntimeParams["application_name"] = "pds-sixta"

	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}

	return &pgSession{conn: conn}, nil
}

func (s *pgSession) query(ctx context.Context, sql string) ([]string, [][]string, error) {
	tx, err := s.conn.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, nil, err
	}
	// The transaction wrote nothing. Rolling back ends it on every path.
	defer func() { _ = tx.Rollback(ctx) }()

	result, err := tx.Query(ctx, sql)
	if err != nil {
		return nil, nil, err
	}
	defer result.Close()

	descriptions := result.FieldDescriptions()
	columns := make([]string, len(descriptions))
	for i, description := range descriptions {
		columns[i] = description.Name
	}
	var rows [][]string
	for result.Next() {
		raw := result.RawValues()
		row := make([]string, len(raw))
		for i, value := range raw {
			row[i] = string(value)
		}
		rows = append(rows, row)
	}
	if err := result.Err(); err != nil {
		return nil, nil, fmt.Errorf("read rows: %w", err)
	}

	return columns, rows, nil
}

func (s *pgSession) close(ctx context.Context) {
	// A close that fails leaves nothing to recover: the process drops the socket.
	_ = s.conn.Close(ctx)
}
