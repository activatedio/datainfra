package gorm_test

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/md5" //nolint:gosec // the server's own form
	"crypto/pbkdf2"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	stdlog "log"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/rs/zerolog"
	zlog "github.com/rs/zerolog/log"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	gormlogger "gorm.io/gorm/logger"

	datagorm "github.com/activatedio/datainfra/pkg/data/gorm"
	"github.com/activatedio/datainfra/pkg/setup"
	"github.com/activatedio/datainfra/pkg/setup/gorm"
)

// isStored says whether stored is what a server keeps for user's password: one
// that lets everybody in without asking has it as well.
func isStored(stored, user, password string) bool {
	if hash, ok := strings.CutPrefix(stored, "md5"); ok {
		return hash == fmt.Sprintf("%x", md5.Sum([]byte(password+user))) //nolint:gosec // the server's own form
	}
	var rounds int
	parts := strings.Split(stored, "$")
	if len(parts) != 3 || parts[0] != "SCRAM-SHA-256" {
		return false
	}
	count, salt64, _ := strings.Cut(parts[1], ":")
	if _, err := fmt.Sscan(count, &rounds); err != nil {
		return false
	}
	salt, err := base64.StdEncoding.DecodeString(salt64)
	if err != nil {
		return false
	}
	salted, err := pbkdf2.Key(sha256.New, password, salt, rounds, sha256.Size)
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, salted)
	mac.Write([]byte("Client Key"))
	key := sha256.Sum256(mac.Sum(nil))
	want, _, _ := strings.Cut(parts[2], ":")
	return base64.StdEncoding.EncodeToString(key[:]) == want
}

// Setup accepts any character in a password and in a name: the app then signs
// in with that password and with no other, and the password is in no output
// and no error, also when the role can't be created.
func TestSetup_AnyPassword(t *testing.T) {

	ctx := context.Background()
	owner := ownerFromEnv()
	db, err := datagorm.NewDB(&owner)
	if err != nil {
		t.Skipf("no postgres: %v", err)
	}
	pool, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = pool.Close() })

	const secret = "s3cret-part"
	cases := map[string]struct {
		password string
		name     string // around a unique part
	}{
		"plain":                   {password: secret, name: "any_%d"},
		"a quote mark":            {password: "a'" + secret, name: "any_%d"},
		"quote marks at the ends": {password: "'" + secret + "'", name: "any_%d"},
		"a backslash":             {password: `a\` + secret + `\`, name: "any_%d"},
		"a backslash and a quote": {password: `\'` + secret + `\\'`, name: "any_%d"},
		"dollar signs":            {password: "$1$$" + secret + "$$?", name: "any_%d"},
		"signs that gorm reads":   {password: "@name ? " + secret + " @p1", name: "any_%d"},
		"another statement":       {password: "a'; SELECT '" + secret, name: "any_%d"},
		"a new line":              {password: "a\n" + secret + "\t--", name: "any_%d"},
		"other letters":           {password: "ñ→" + secret, name: "any_%d"},
		"a long one":              {password: strings.Repeat(`a'\$`, 1000) + secret, name: "any_%d"},
		"a name to quote":         {password: secret, name: `An"y-'%d $1`},
	}

	sink := &bytes.Buffer{}
	previousLogger, previousGorm := zlog.Logger, gormlogger.Default
	zlog.Logger = zerolog.New(sink).Level(zerolog.TraceLevel)
	gormlogger.Default = gormlogger.New(stdlog.New(sink, "", 0), gormlogger.Config{LogLevel: gormlogger.Info})
	t.Cleanup(func() { zlog.Logger, gormlogger.Default = previousLogger, previousGorm })

	// signIn is who the server says config is.
	signIn := func(config datagorm.Config) (string, error) {
		db, err := datagorm.NewDB(&config)
		if err != nil {
			return "", err
		}
		pool, err := db.DB()
		if err != nil {
			return "", err
		}
		defer func() { _ = pool.Close() }()
		var user string
		return user, db.Raw("SELECT current_user").Scan(&user).Error
	}

	stranger := owner
	stranger.Password += "x"
	_, err = signIn(stranger)
	asks := err != nil // a local Yugabyte may let everybody in

	for k, v := range cases {
		t.Run(k, func(t *testing.T) {
			sink.Reset()
			name := fmt.Sprintf(v.name, time.Now().UnixNano())
			app := datagorm.Config{Dialect: "postgres", Host: owner.Host, Port: owner.Port,
				Username: name, Password: v.password, Name: name, EnableSQLLogging: true}
			ownerConfig := owner
			ownerConfig.EnableSQLLogging = true
			unit := gorm.NewSetup(gorm.SetupParams{OwnerConfig: &gorm.OwnerGormConfig{Config: ownerConfig}, AppConfig: &app})
			defer func() { assert.NoError(t, unit.Teardown(ctx)) }()

			require.NoError(t, unit.Setup(ctx, setup.Params{FailOnExisting: true}))

			user, err := signIn(app)
			require.NoError(t, err)
			assert.Equal(t, name, user)
			var stored string
			require.NoError(t, db.Raw("SELECT rolpassword FROM pg_authid WHERE rolname = ?", name).Scan(&stored).Error)
			assert.True(t, isStored(stored, name, v.password), "the server has another password")
			assert.False(t, isStored(stored, name, v.password+"x"))
			if asks {
				wrong := app
				wrong.Password += "x"
				_, err = signIn(wrong)
				require.Error(t, err, "the server asks for the password")
				assert.NotContains(t, err.Error(), secret)
			}

			// The app's role may create no other.
			second := app
			second.Username, second.Name = name+"2", name+"2"
			_, err = signIn(second)
			require.Error(t, err)
			err = gorm.NewSetup(gorm.SetupParams{OwnerConfig: &gorm.OwnerGormConfig{Config: app}, AppConfig: &second}).Setup(ctx, setup.Params{})
			require.EqualError(t, err, "creating the role: SQLSTATE 42501")
			var pg *pgconn.PgError
			require.ErrorAs(t, err, &pg)
			assert.Equal(t, pgconn.PgError{Code: "42501"}, *pg, "nothing of the server's text below it")

			assert.Contains(t, sink.String(), "CREATE DATABASE", "gorm's logger must have been captured, or this test proves nothing")
			assert.NotContains(t, sink.String(), secret)
			assert.NotContains(t, sink.String(), "CREATE USER")
		})
	}

	t.Run("a NUL character is refused", func(t *testing.T) {
		name := fmt.Sprintf("any_%d", time.Now().UnixNano())
		app := datagorm.Config{Dialect: "postgres", Host: owner.Host, Port: owner.Port, Username: name, Password: "a\x00" + secret, Name: name}
		err := gorm.NewSetup(gorm.SetupParams{OwnerConfig: &gorm.OwnerGormConfig{Config: owner}, AppConfig: &app}).Setup(ctx, setup.Params{})
		require.ErrorContains(t, err, "NUL")
		assert.NotContains(t, err.Error(), secret)
	})
}
