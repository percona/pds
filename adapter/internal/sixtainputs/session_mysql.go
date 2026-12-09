package sixtainputs

import (
	"context"
	"database/sql"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
)

// The limits of the MySQL collector's own session, beside the ones the
// PostgreSQL session shares. They bound what a read can cost a database that is
// also serving its application.
const (
	mysqlDefaultPort = "3306"
	// mysqlReadTimeout ends a read of the wire that stalls. It is longer than the
	// statement limit, which MySQL applies to SELECT statements only.
	mysqlReadTimeout = 15 * time.Second
	// lockWaitSeconds bounds a wait for a metadata lock, which MySQL otherwise
	// holds for a year.
	lockWaitSeconds = "2"
	// groupConcatMaxLen is large enough that a table's whole definition fits in
	// one value instead of being cut short.
	groupConcatMaxLen = "1048576"
)

// mysqlSession is a session over one pinned connection.
type mysqlSession struct {
	db   *sql.DB
	conn *sql.Conn
}

// mysqlConfig reads a mysql:// address into the driver's configuration. Only the
// user, password, host, port and schema are read from the address: its query
// parameters are ignored, so an address cannot loosen the session. The session's
// own limits are set here, after the address is read.
func mysqlConfig(connection string) (*mysql.Config, error) {
	// The parse error would quote the address, and the address holds the password.
	parsed, err := url.Parse(connection)
	if err != nil || parsed.Scheme != "mysql" || parsed.Hostname() == "" || parsed.User == nil {
		return nil, errBadConnection
	}
	port := parsed.Port()
	if port == "" {
		port = mysqlDefaultPort
	}

	cfg := mysql.NewConfig()
	cfg.User = parsed.User.Username()
	cfg.Passwd, _ = parsed.User.Password()
	cfg.Net = "tcp"
	cfg.Addr = net.JoinHostPort(parsed.Hostname(), port)
	cfg.DBName = strings.TrimPrefix(parsed.Path, "/")
	cfg.Timeout = connectTimeout
	cfg.ReadTimeout = mysqlReadTimeout
	cfg.WriteTimeout = connectTimeout
	// Encrypt when the server can, without insisting: a database in the
	// environment may not offer TLS, and the address is inside it.
	cfg.TLSConfig = "preferred"
	cfg.Params = map[string]string{
		"max_execution_time":   statementTimeoutMillis,
		"lock_wait_timeout":    lockWaitSeconds,
		"group_concat_max_len": groupConcatMaxLen,
		// Timestamps in the catalog come back in UTC, whatever the server's zone.
		"time_zone": "'+00:00'",
	}

	return cfg, nil
}

// openMySQL connects with the database's own admin credentials, in a session
// that is read-only by default. Statements also run in READ ONLY transactions,
// so a proxy that resets the session still cannot let a write through.
func openMySQL(ctx context.Context, connection string) (session, error) {
	cfg, err := mysqlConfig(connection)
	if err != nil {
		return nil, err
	}
	connector, err := mysql.NewConnector(cfg)
	if err != nil {
		return nil, errBadConnection
	}
	db := sql.OpenDB(connector)
	// One connection, pinned below, so the session's settings apply to every
	// statement the read sends.
	db.SetMaxOpenConns(1)

	conn, err := db.Conn(ctx)
	if err != nil {
		_ = db.Close()

		return nil, err
	}
	if _, err := conn.ExecContext(ctx, "SET SESSION TRANSACTION READ ONLY"); err != nil {
		_ = conn.Close()
		_ = db.Close()

		return nil, err
	}

	return &mysqlSession{db: db, conn: conn}, nil
}

func (s *mysqlSession) query(ctx context.Context, statement string) ([]string, [][]string, error) {
	tx, err := s.conn.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, nil, err
	}
	// The transaction wrote nothing. Rolling back ends it on every path.
	defer func() { _ = tx.Rollback() }()

	result, err := tx.QueryContext(ctx, statement)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = result.Close() }()

	columns, err := result.Columns()
	if err != nil {
		return nil, nil, err
	}
	var rows [][]string
	for result.Next() {
		raw := make([]sql.RawBytes, len(columns))
		targets := make([]any, len(columns))
		for i := range raw {
			targets[i] = &raw[i]
		}
		if err := result.Scan(targets...); err != nil {
			return nil, nil, fmt.Errorf("read rows: %w", err)
		}
		// A NULL is nil bytes and becomes the empty string. The bytes are only
		// valid until the next row, so they are copied here.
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

func (s *mysqlSession) close(context.Context) {
	// A close that fails leaves nothing to recover: the process drops the socket.
	_ = s.conn.Close()
	_ = s.db.Close()
}
