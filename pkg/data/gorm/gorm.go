package gorm

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/activatedio/datainfra/pkg/data"
)

// ErrDBNotInContext is returned by GetDB when the provided context has no
// *gorm.DB attached. The usual cause is that NewContextBuilder.Build was not
// invoked on the context (or WithDB was not called explicitly).
var ErrDBNotInContext = errors.New("gorm: DB not in context")

const (
	// DialectPostgres is the dialect name for PostgreSQL databases.
	DialectPostgres = "postgres"
	// DialectSqlite is the dialect name for SQLite databases.
	DialectSqlite = "sqlite"
)

// postgresDSN renders the libpq keyword DSN, with TLS settings only when
// configured so the driver defaults hold otherwise. Its password is empty:
// openPostgres sets the real one.
func postgresDSN(config *Config) string {
	dsn := fmt.Sprintf("host=%s port=%d user=%s password='' dbname=%s",
		dsnValue(config.Host), config.Port, dsnValue(config.Username), dsnValue(config.Name))
	if config.SSLMode != "" {
		dsn += " sslmode=" + dsnValue(config.SSLMode)
	}
	if config.SSLRootCert != "" {
		dsn += " sslrootcert=" + dsnValue(config.SSLRootCert)
	}
	if config.Schema != "" {
		dsn += " search_path=" + config.Schema
	}
	return dsn
}

var dsnEscapes = strings.NewReplacer(`\`, `\\`, `'`, `\'`)

// dsnValue quotes a value of a keyword DSN, so that it may hold any character.
func dsnValue(v string) string { return "'" + dsnEscapes.Replace(v) + "'" }

// openPostgres returns the pool for config, which connects on first use. The
// password is set on the parsed settings and is never part of a DSN: it may
// hold any character, and the error about a DSN that doesn't parse quotes it.
func openPostgres(config *Config) (*sql.DB, error) {
	settings, err := pgx.ParseConfig(postgresDSN(config))
	if err != nil {
		return nil, err
	}
	if config.Password != "" {
		settings.Password = config.Password
	}
	return stdlib.OpenDB(*settings), nil
}

var schemaName = regexp.MustCompile(`^[a-z_][a-z0-9_]{0,62}$`)

// ValidateSchema reports whether a schema name is safe to put in a DSN and
// in DDL unquoted: a lower-case SQL identifier of at most 63 bytes.
func ValidateSchema(schema string) error {
	if schema != "" && !schemaName.MatchString(schema) {
		return fmt.Errorf("schema %q: want a lower-case SQL identifier ([a-z_][a-z0-9_]*, at most 63 bytes)", schema)
	}
	return nil
}

// NewDB opens a gorm connection for the configured dialect.
func NewDB(config *Config) (*gorm.DB, error) {

	var dialector gorm.Dialector

	switch config.Dialect {

	case DialectPostgres:
		if err := ValidateSchema(config.Schema); err != nil {
			return nil, err
		}
		conn, err := openPostgres(config)
		if err != nil {
			return nil, err
		}
		dialector = postgres.New(postgres.Config{Conn: conn})
	case DialectSqlite:
		dialector = sqlite.Open(fmt.Sprintf("%s?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)", config.Name))
	default:
		panic("unexpected dialect " + config.Dialect)
	}

	db, err := gorm.Open(dialector, &gorm.Config{
		SkipDefaultTransaction: !config.EnableDefaultTransaction,
		QueryFields:            config.QueryFields,
		Logger: func() logger.Interface {
			if config.EnableSQLLogging {
				return logger.Default.LogMode(logger.Info)
			}
			return nil
		}(),
	})

	if err != nil {
		return nil, err
	}

	var _db *sql.DB
	_db, err = db.DB()
	if err != nil {
		return nil, err
	}

	applyPool(_db, config)

	return db, err

}

// pool is the part of *sql.DB a Config's pool fields set.
type pool interface {
	SetMaxIdleConns(n int)
	SetMaxOpenConns(n int)
	SetConnMaxIdleTime(d time.Duration)
	SetConnMaxLifetime(d time.Duration)
}

// applyPool sets each pool field the Config names and leaves the rest at
// database/sql's default. SQLite has one writer, so it runs one open
// connection regardless.
func applyPool(p pool, config *Config) {
	if config.MaxIdleConns != nil {
		p.SetMaxIdleConns(*config.MaxIdleConns)
	}
	if config.ConnMaxIdleTime != nil {
		p.SetConnMaxIdleTime(*config.ConnMaxIdleTime)
	}
	if config.ConnMaxLifetime != nil {
		p.SetConnMaxLifetime(*config.ConnMaxLifetime)
	}
	switch config.Dialect {
	case DialectPostgres:
		if config.MaxOpenConns != nil {
			p.SetMaxOpenConns(*config.MaxOpenConns)
		}
	case DialectSqlite:
		p.SetMaxOpenConns(1)
	default:
		panic("unexpected dialect " + config.Dialect)
	}
}

type contextKey struct {
	name string
}

var dbKey = contextKey{
	name: "db",
}

// WithDB returns a new context with the provided *gorm.DB instance stored in it under a specific key.
func WithDB(ctx context.Context, db *gorm.DB) context.Context {
	return context.WithValue(ctx, dbKey, db)
}

type contextBuilder struct {
	rootDB *gorm.DB
}

// Build injects the rootDB from the contextBuilder into the given context and returns the updated context.
func (c *contextBuilder) Build(ctx context.Context) context.Context {
	return WithDB(ctx, c.rootDB)
}

// NewContextBuilder initializes and returns a ContextBuilder with the provided database connection.
func NewContextBuilder(db *gorm.DB) data.ContextBuilder {
	return &contextBuilder{
		rootDB: db,
	}
}

// GetDB retrieves the *gorm.DB instance from the provided context.
// Returns ErrDBNotInContext when no DB has been attached.
func GetDB(ctx context.Context) (*gorm.DB, error) {

	tx, ok := ctx.Value(dbKey).(*gorm.DB)
	if !ok {
		return nil, ErrDBNotInContext
	}
	return tx, nil
}
