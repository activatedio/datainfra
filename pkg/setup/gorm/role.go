package gorm

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/pkg/errors"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"

	datagorm "github.com/activatedio/datainfra/pkg/data/gorm"
)

// identifier quotes a name for DDL, so that it may hold any character. It then
// keeps its case, as the driver does when it connects.
func identifier(name string) string { return pgx.Identifier{name}.Sanitize() }

var literalEscapes = strings.NewReplacer(`\`, `\\`, `'`, `\'`)

// literal quotes a value for DDL, which takes no parameters. The E form means
// the same whatever standard_conforming_strings is.
func literal(value string) string { return "E'" + literalEscapes.Replace(value) + "'" }

const (
	createRoleAttempts = 5
	createRoleBaseWait = 100 * time.Millisecond
)

// createRole creates a role that signs in with password. The statement's text
// holds the password, so it goes to the driver and not through gorm, whose
// logger prints statements, and its error names the SQLSTATE alone: the
// server's message can quote the statement.
func createRole(db *gorm.DB, name, password string) error {
	if strings.ContainsRune(password, 0) {
		return errors.New("creating the role: the password holds a NUL character, which PostgreSQL doesn't take")
	}
	pool, err := db.DB()
	if err != nil {
		return err
	}
	stmt := fmt.Sprintf("CREATE USER %s WITH PASSWORD %s", identifier(name), literal(password))
	for attempt := 1; ; attempt++ {
		_, err = pool.ExecContext(context.Background(), stmt)
		if err == nil {
			return nil
		}
		if attempt == createRoleAttempts || !datagorm.IsSerializationFailure(err) {
			return withoutText(err)
		}
		log.Warn().Int("attempt", attempt).Err(withoutText(err)).Msg("retrying the role's creation after serialization failure")
		time.Sleep(time.Duration(attempt) * createRoleBaseWait)
	}
}

// withoutText is err without the server's words. What is left below it is the
// SQLSTATE, by which datagorm's checks still know it.
func withoutText(err error) error {
	var pg *pgconn.PgError
	if !errors.As(err, &pg) {
		return err
	}
	return &roleError{code: pg.Code}
}

type roleError struct{ code string }

func (e *roleError) Error() string { return "creating the role: SQLSTATE " + e.code }

func (e *roleError) Unwrap() error { return &pgconn.PgError{Code: e.code} }
