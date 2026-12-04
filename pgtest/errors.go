package pgtest

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
)

// ErrNotConnected is returned when a client could not connect to the server.
// An error that matches it wraps pgx's error. pgx keeps the password out of
// its messages where it can, but a URI with a typo, such as an unescaped @ in
// the password, can show part of it. A retry will not fix an unreadable URI.
//
// ErrInvalidURI matches it too, so one errors.Is(err, ErrNotConnected) check
// covers an unreadable URI here as it does in mongotest.
//
// Start and StartWithOptions can also return errors from the postgres
// package, such as postgres.ErrNotReady, and from the dockerclient package,
// such as dockerclient.ErrConnectionFailed.
var ErrNotConnected = errors.New("pgtest: cannot connect to the server")

// ErrInvalidURI is returned by Attach for a URI that is empty or that pgx
// cannot read. It matches ErrNotConnected too, as mongotest.Attach's error
// does. pgx also reads the PG* variables, so a valid URI can be refused
// because of one. The error never includes pgx's reason, which can quote part
// of the password.
var ErrInvalidURI error = invalidURIError{}

// invalidURIError is the type of ErrInvalidURI. A wrapped ErrNotConnected
// would append its text after the advice.
type invalidURIError struct{}

func (invalidURIError) Error() string {
	return "pgtest: the URI given to Attach is empty or cannot be read. " +
		"Pass one such as postgres://user:password@host:5432/database, and if it comes from a variable such as DATABASE_URL, check that the variable is set"
}

func (invalidURIError) Is(target error) bool { return target == ErrNotConnected }

// ErrConnectionsHeld means the code under test still held a connection when
// the clients were closed. Stop returns it, and Run and DatabaseFor fail the
// test with it. The message gives the count.
var ErrConnectionsHeld = errors.New("pgtest: connections are still in use")

// heldError says how many connections were still in use when a pool was
// closed. It matches ErrConnectionsHeld.
type heldError struct{ count int32 }

func (e *heldError) Error() string {
	connections := fmt.Sprintf("%d connections were", e.count)
	if e.count == 1 {
		connections = "1 connection was"
	}
	return "pgtest: " + connections + " still in use when the clients were closed. " +
		"Close every Rows, Scan every QueryRow, commit or roll back every Tx, and release every Conn"
}

func (e *heldError) Is(target error) bool { return target == ErrConnectionsHeld }

// ErrInvalidEnvironment is returned by Start and StartWithOptions when pgx
// cannot read the container's connection string. That string is always
// valid, so a PG* variable that pgx also reads must hold a value it cannot
// use, such as a PGSERVICE that names no service or a PGCONNECT_TIMEOUT that
// is not a number. PGHOST and PGSSLMODE cannot cause it: the string
// overrides them. pgx does not say which variable is at fault, so the message
// lists every PG* variable that is set, by name and never by value.
var ErrInvalidEnvironment = errors.New("pgtest: pgx could not use a PG* variable in the environment")

// environmentError names the PG* variables that were set when the
// container's connection string could not be read. It matches
// ErrInvalidEnvironment.
type environmentError struct{ names []string }

func (e *environmentError) Error() string {
	return "pgtest: cannot read the container's connection string. pgx could not use one of the PG* variables set in the environment. " +
		"Correct or unset it: " + strings.Join(e.names, ", ")
}

func (e *environmentError) Is(target error) bool { return target == ErrInvalidEnvironment }

// pgVariables returns the names of the PG* variables that are set to a
// value, sorted. It never returns a value, because PGPASSWORD is one.
func pgVariables() []string {
	var names []string
	for _, kv := range os.Environ() {
		name, value, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(name, "PG") && value != "" {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}
