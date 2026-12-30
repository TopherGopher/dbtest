package pgtest

import (
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWithoutPoolSettings(t *testing.T) {
	for _, test := range []struct {
		name string
		in   string
		want string
	}{
		{"URL one pool setting", "postgres://u:pw@h:5432/app?pool_max_conns=4", "postgres://u:pw@h:5432/app"},
		{"URL keeps other parameters", "postgres://h/db?sslmode=disable&pool_max_conns=4&application_name=a", "postgres://h/db?sslmode=disable&application_name=a"},
		{"URL no query", "postgres://h/db", "postgres://h/db"},
		{"URL only pool settings", "postgres://h/db?pool_min_conns=1&pool_ping_timeout=2s", "postgres://h/db"},
		{"URL path with slashes", "postgres://h/db/with/slashes?pool_max_conns=4", "postgres://h/db/with/slashes"},
		{"keyword/value one pool setting", "host=h dbname=app pool_max_conns=4", "host=h dbname=app"},
		{"keyword/value keeps a quoted value", "host=h password='a b' pool_max_conns=4", "host=h password='a b'"},
		{"keyword/value every pool setting", "host=h pool_max_conns=4 pool_min_conns=1 pool_ping_timeout=2s", "host=h"},
		{"keyword/value no pool setting", "host=h dbname=app", "host=h dbname=app"},
		{"empty", "", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			assert.Equal(t, test.want, withoutPoolSettings(test.in))
		})
	}
}

func FuzzWithoutPoolSettings(f *testing.F) {
	f.Setenv("PGPASSFILE", f.TempDir()+"/none")
	for _, uri := range []string{
		"postgres://h/db?pool_max_conns=4",
		"postgres://h/db?sslmode=disable&pool_max_conns=4&pool_min_conns=1",
		"postgresql://h",
		"postgres://u:pw@h:5432/app?pool_ping_timeout=2s",
		"host=h dbname=app pool_max_conns=4",
		"host=h password='a b' pool_ping_timeout=2s",
		"host=h pool_max_conns=4",
		"host='local host' pool_max_conns=4",
		"",
	} {
		f.Add(uri)
	}
	f.Fuzz(func(t *testing.T, uri string) {
		if strings.ContainsRune(uri, 0) {
			t.Skip("a connection string never holds a NUL")
		}
		before, err := pgconn.ParseConfig(uri)
		if err != nil {
			return
		}
		after, err := pgconn.ParseConfig(withoutPoolSettings(uri))
		require.NoError(t, err, "a connection string pgx reads is still one it reads once the pgxpool settings are removed")
		for key := range after.RuntimeParams {
			assert.False(t, isPoolKey(key), "no pgxpool setting is left: %s", key)
		}
		deletePoolKeys(before.RuntimeParams)
		assert.Equal(t, settingsOf(before), settingsOf(after), "only the pgxpool settings change")
	})
}

// deletePoolKeys removes the pgxpool settings from a parsed connection
// string's runtime parameters, so what is left can be compared with one
// parsed from a string that never had them.
func deletePoolKeys(params map[string]string) {
	for key := range params {
		if isPoolKey(key) {
			delete(params, key)
		}
	}
}
