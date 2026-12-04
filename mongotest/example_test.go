package mongotest_test

import (
	"context"
	"log"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tophergopher/dbtest/mongotest"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
)

// These examples are compiled but not run, because they need a Docker
// daemon.

// Run is all a test needs: a connected client, and a container that is
// removed when the test ends.
func ExampleRun() {
	var t *testing.T // the test's own t
	orders := mongotest.Run(t).Database("shop").Collection("orders")

	_, err := orders.InsertOne(t.Context(), bson.M{"item": "book"})
	require.NoError(t, err)
}

// Options are chained onto DefaultOptions. A replica set is ready for
// transactions when RunWithOptions returns.
func ExampleRunWithOptions() {
	var t *testing.T // the test's own t
	inst := mongotest.RunWithOptions(t, mongotest.DefaultOptions().WithReplicaSet("rs0"))
	orders := inst.Database("shop").Collection("orders")

	session, err := inst.StartSession()
	require.NoError(t, err)
	defer session.EndSession(t.Context())

	_, err = session.WithTransaction(t.Context(), func(ctx mongo.SessionContext) (any, error) {
		return orders.InsertOne(ctx, bson.M{"item": "book"})
	})
	require.NoError(t, err)
}

// server is the instance a package's tests share.
var server *mongotest.Instance

// One server can serve every test in a package. This is the body of the
// TestMain that starts it. Main stops the server before the process exits,
// which a deferred Stop followed by os.Exit would not.
func ExampleMain() {
	var m *testing.M // TestMain's own m
	os.Exit(mongotest.Main(m, func(inst *mongotest.Instance) {
		server = inst
	}))
}

// Start gives a server the caller stops, outside a TestMain. In a TestMain,
// use Main, since os.Exit would skip a deferred Stop.
func ExampleStart() {
	ctx := context.Background()
	var err error
	if server, err = mongotest.Start(ctx); err != nil {
		log.Fatal(err)
	}
	defer server.Stop(ctx)
	// ... use the server
}

// Tests that share a server each take a database of their own, which is
// dropped when the test ends.
func ExampleInstance_DatabaseFor() {
	var t *testing.T // the test's own t
	orders := server.DatabaseFor(t).Collection("orders")

	_, err := orders.InsertOne(t.Context(), bson.M{"item": "book"})
	require.NoError(t, err)
}

// Attach connects to a server that is already running, such as a CI service
// container. Its instance has no container, and Stop only disconnects.
func ExampleAttach() /* --8<-- [start:attach] */ {
	ctx := context.Background()
	inst, err := mongotest.Attach(ctx, "mongodb://localhost:27017")
	if err != nil {
		log.Fatal(err)
	}
	defer inst.Stop(ctx)
} // --8<-- [end:attach]
