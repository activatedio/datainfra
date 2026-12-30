package gorm

import (
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A connection's settings may hold any character, and each arrives as it is.
func TestPostgresDSN_AnyCharacter(t *testing.T) {

	cases := map[string]string{
		"plain":           "plain",
		"a quote mark":    `a'b`,
		"quote marks":     `''a''`,
		"a backslash":     `a\b\`,
		"both":            `\'a\\'`,
		"a space":         ` a b `,
		"another setting": `a host=elsewhere`,
		"an address":      `u:p@h/d?x=y`,
	}
	for k, v := range cases {
		t.Run(k, func(t *testing.T) {
			got, err := pgx.ParseConfig(postgresDSN(&Config{Host: "h", Port: 5432, Username: v, Name: v, Password: "p"}))
			require.NoError(t, err)
			assert.Equal(t, v, got.User)
			assert.Equal(t, v, got.Database)
			assert.Equal(t, "h", got.Host)
			assert.Empty(t, got.Password, "set by openPostgres")
		})
	}
}

// Settings that can't be read are quoted in the error, and the password isn't
// among them.
func TestNewDB_ErrorHasNoPassword(t *testing.T) {
	const secret = "s3cret"
	for _, password := range []string{secret, "a'" + secret, `a\'` + secret, "a " + secret, "'" + secret + "'" + secret} {
		_, err := NewDB(&Config{Dialect: DialectPostgres, Host: "h", Port: 5432, Username: "u", Name: "d", Password: password, SSLMode: "none such"})
		require.ErrorContains(t, err, "sslmode")
		assert.NotContains(t, err.Error(), secret)
	}
}
