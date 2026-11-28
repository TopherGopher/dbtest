package pgtest

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// plainIdentifier is what a database name keeps to: lowercase ASCII letters,
// digits and underscores, which read the same quoted or not.
var plainIdentifier = regexp.MustCompile(`^[a-z0-9_]+$`)

// FuzzDatabaseName checks, for any test name, the rules a database name is
// held to.
func FuzzDatabaseName(f *testing.F) {
	for _, test := range []string{
		"",
		"TestOrders",
		"TestOrders/v1.5_upgrade",
		`TestOrders/a_"quoted"_word`,
		"TestOrders/drop_table;--",
		"TestOrders/café_au_lait",
		strings.Repeat("TestOrders/", 20),
		"TestOrders/" + strings.Repeat("é", 40),
	} {
		f.Add(test)
	}
	f.Fuzz(func(t *testing.T, test string) {
		name := databaseName(test)

		assert.LessOrEqual(t, len(name), 63, "the server cuts a name longer than 63 bytes, so two tests could share one")
		assert.Regexp(t, plainIdentifier, name, "the name needs no care in a caller's own SQL")
		assert.NotEqual(t, name, databaseName(test), "two databases for one test, or for the same test in two processes, never collide")
	})
}

// FuzzWithDatabase checks that changing the database in a connection string,
// in either form, changes the database pgx reads from it and nothing else.
func FuzzWithDatabase(f *testing.F) {
	// pgx would read a password from this file, and which it picks depends
	// on the database.
	f.Setenv("PGPASSFILE", f.TempDir()+"/none")
	ca := writeCA(f)
	for _, uri := range []string{
		"postgres://[/]",
		"postgres://[fe80::1/x]:5432/db?sslmode=disable",
		"postgres://u@[::1?x],h/db",
		"postgres://localhost/db?sslmode=verify-full&sslrootcert=" + url.QueryEscape(ca),
		"host=localhost sslmode=verify-full sslrootcert=" + quoteValue(ca),
		"postgres://postgres:secret@localhost:5432/postgres?sslmode=disable",
		"postgresql://localhost",
		"postgres://localhost:5432?sslmode=disable",
		"postgres://u:p@h/postgres?dbname=postgres&sslmode=disable",
		"postgres://h/db? dbname=other&database=other&",
		"postgres://h1:5432,[::1]:5433,h3/db/with/slashes?application_name=a",
		"postgres://u@h/?",
		"postgres://u:p?w@h/db",
		"host=localhost port=5432 user=postgres password=secret dbname=postgres sslmode=disable",
		"dbname=other host=localhost",
		"host='local host' password='it\\'s'",
		"host=localhost dbname=",
		"host=localhost password=\\",
		"host=localhost password=a\\",
		"",
	} {
		for _, name := range []string{"testorders_1a2b3c4d", "a name with 'quotes', \\, spaces and %"} {
			f.Add(uri, name)
		}
	}
	f.Fuzz(func(t *testing.T, uri, name string) {
		if name == "" || strings.ContainsRune(name, 0) {
			t.Skip("a database's name is never empty and never holds a NUL")
		}
		changed := withDatabase(uri, name)
		before, err := pgconn.ParseConfig(uri)
		if err != nil {
			return
		}

		after, err := pgconn.ParseConfig(changed)

		require.NoError(t, err, "a connection string pgx reads is still one it reads once the database is changed")
		assert.Equal(t, name, after.Database, "it names the test's database")
		assert.Equal(t, settingsOf(before), settingsOf(after), "and nothing else about the connection changes")
	})
}

// target is one server a connection may be made to.
type target struct {
	Host       string
	Port       uint16
	TLS        bool
	ServerName string
	Insecure   bool
	RootCAs    bool
}

// settings is everything a parsed connection string says except its
// database, in a form that can be compared.
type settings struct {
	Targets            []target
	User, Password     string
	RuntimeParams      map[string]string
	ConnectTimeout     time.Duration
	Kerberos           [2]string
	SSL                [2]string
	Protocol           [2]string
	ChannelBinding     string
	RequireAuth        string
	TargetSessionAttrs uintptr
}

func settingsOf(c *pgconn.Config) settings {
	s := settings{
		Targets:            []target{targetOf(c.Host, c.Port, c.TLSConfig)},
		User:               c.User,
		Password:           c.Password,
		RuntimeParams:      c.RuntimeParams,
		ConnectTimeout:     c.ConnectTimeout,
		Kerberos:           [2]string{c.KerberosSrvName, c.KerberosSpn},
		SSL:                [2]string{c.SSLNegotiation, c.SSLCertMode},
		Protocol:           [2]string{c.MinProtocolVersion, c.MaxProtocolVersion},
		ChannelBinding:     c.ChannelBinding,
		RequireAuth:        c.RequireAuth,
		TargetSessionAttrs: reflect.ValueOf(c.ValidateConnect).Pointer(),
	}
	for _, fb := range c.Fallbacks {
		s.Targets = append(s.Targets, targetOf(fb.Host, fb.Port, fb.TLSConfig))
	}
	return s
}

func targetOf(host string, port uint16, config *tls.Config) target {
	t := target{Host: host, Port: port, TLS: config != nil}
	if config != nil {
		t.ServerName, t.Insecure = config.ServerName, config.InsecureSkipVerify
		t.RootCAs = config.RootCAs != nil
	}
	return t
}

func TestPrintingADatabaseHidesThePassword(t *testing.T) {
	config, err := pgxpool.ParseConfig("postgres://someone:hunter2@localhost/postgres")
	require.NoError(t, err, "the connection string parses")
	d := &Database{name: "orders", config: config}

	assert.NotContains(t, fmt.Sprintf("%+v", d), "hunter2", "fmt does not show the password of a database it prints")
}

// writeCA writes a CA certificate to a file, for a connection string's
// sslrootcert, and returns the file's path.
func writeCA(f *testing.F) string {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(f, err, "a key for the CA is made")
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "pgtest"},
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	require.NoError(f, err, "the CA certificate is made")
	path := filepath.Join(f.TempDir(), "ca.pem")
	require.NoError(f, os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600), "the CA is written")
	return path
}
