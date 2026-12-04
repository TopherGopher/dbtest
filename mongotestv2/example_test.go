package mongotestv2_test

import (
	"context"
	"log"
	"os"
	"testing"

	"github.com/tophergopher/dbtest/mongotestv2"
	"go.mongodb.org/mongo-driver/v2/bson"
)

// These examples are compiled but not run, because they need a Docker
// daemon.

// Run is all a test needs: a connected client, and a container that is
// removed when the test ends.
func ExampleRun() {
	var t *testing.T // the test's own t
	orders := mongotestv2.Run(t).Database("shop").Collection("orders")
	_, _ = orders.InsertOne(t.Context(), bson.M{"item": "book"})
}

// Options are chained onto DefaultOptions. A replica set is ready for
// transactions when Run returns.
func ExampleRunWithOptions() {
	var t *testing.T // the test's own t
	inst := mongotestv2.RunWithOptions(t, mongotestv2.DefaultOptions().WithReplicaSet("rs0"))
	orders := inst.Database("shop").Collection("orders")
	session, err := inst.StartSession()
	if err != nil {
		t.Fatal(err)
	}
	defer session.EndSession(t.Context())
	_, err = session.WithTransaction(t.Context(), func(ctx context.Context) (any, error) {
		return orders.InsertOne(ctx, bson.M{"item": "book"})
	})
	if err != nil {
		t.Fatal(err)
	}
}

// server is the instance a package's tests share.
var server *mongotestv2.Instance

// One server can serve every test in a package. This is the body of the
// TestMain that starts it. Main stops the server before the process exits,
// which a deferred Stop followed by os.Exit would not.
func ExampleMain() {
	var m *testing.M // TestMain's own m
	os.Exit(mongotestv2.Main(m, func(inst *mongotestv2.Instance) {
		server = inst
	}))
}

// Start gives a server the caller stops, outside a TestMain. In a TestMain,
// use Main, since os.Exit would skip a deferred Stop.
func ExampleStart() {
	ctx := context.Background()
	server, err := mongotestv2.Start(ctx) // a real TestMain assigns this to a package variable
	if err != nil {
		log.Fatal(err)
	}
	defer server.Stop(ctx)
	// ... use the server
}

// Tests that share a server each take a database of their own, which is
// dropped when the test ends.
func ExampleInstance_DatabaseFor() {
	var t *testing.T                 // the test's own t
	var server *mongotestv2.Instance // the server the package's tests share
	orders := server.DatabaseFor(t).Collection("orders")
	_, _ = orders.InsertOne(t.Context(), bson.M{"item": "book"})
}

// Attach connects to a server that is already running, such as a CI service
// container. Its instance has no container, and Stop only disconnects.
func ExampleAttach() {
	ctx := context.Background()
	inst, err := mongotestv2.Attach(ctx, "mongodb://localhost:27017")
	if err != nil {
		log.Fatal(err)
	}
	defer inst.Stop(ctx)
}
