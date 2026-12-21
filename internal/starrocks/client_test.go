package starrocks

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/kubeflow/semantic-operator/internal/dbclient"
)

// The guards below all return before any network dial, so these tests need no
// live StarRocks. They lock in the passthrough preconditions.

func TestQueryRejectsExpiredToken(t *testing.T) {
	c, err := Open(Config{Host: "example.invalid", TLSEnabled: true})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = c.Close() }()

	cred := dbclient.EngineCredential{
		Token:      "header.payload.sig",
		EngineUser: "alice",
		Expiry:     time.Now().Add(-time.Hour),
	}
	_, _, err = c.Query(context.Background(), cred, "SELECT 1")
	if err == nil || !strings.Contains(err.Error(), "expired") {
		t.Fatalf("want expiry error, got %v", err)
	}
}

func TestQueryRejectsMissingEngineUser(t *testing.T) {
	c, err := Open(Config{Host: "example.invalid", TLSEnabled: true})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = c.Close() }()

	cred := dbclient.EngineCredential{Token: "header.payload.sig"} // no EngineUser
	_, _, err = c.Query(context.Background(), cred, "SELECT 1")
	if err == nil || !strings.Contains(err.Error(), "engine user") {
		t.Fatalf("want missing-engine-user error, got %v", err)
	}
}

func TestQueryRequiresTLSForPassthrough(t *testing.T) {
	c, err := Open(Config{Host: "example.invalid"}) // TLS disabled
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = c.Close() }()

	cred := dbclient.EngineCredential{Token: "header.payload.sig", EngineUser: "alice"}
	_, _, err = c.Query(context.Background(), cred, "SELECT 1")
	if err == nil || !strings.Contains(err.Error(), "TLS") {
		t.Fatalf("want TLS-required error, got %v", err)
	}
}

func TestClientSupportsPerRequestIdentity(t *testing.T) {
	c, err := Open(Config{Host: "example.invalid", TLSEnabled: true})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = c.Close() }()

	if _, ok := any(c).(dbclient.PerRequestIdentityClient); !ok {
		t.Fatal("StarRocks client must implement dbclient.PerRequestIdentityClient")
	}
}

// Every connection, pooled or per-request, opens with SET time_zone, so day
// boundaries of timestamp-with-zone columns do not depend on the cluster.
func TestBaseConfigSetsTheSessionTimeZone(t *testing.T) {
	mc := baseConfig("h:9030", "u", "p", nil, "UTC")
	if got := mc.Params["time_zone"]; got != "'UTC'" {
		t.Fatalf("time_zone param = %q, want 'UTC'", got)
	}
	if mc := baseConfig("h:9030", "u", "p", nil, ""); len(mc.Params) != 0 {
		t.Fatalf("an empty zone must leave the engine default, got %v", mc.Params)
	}
}

func TestOpenRejectsAnUnsafeTimeZone(t *testing.T) {
	for _, tz := range []string{"UTC'; DROP", "America/Los Angeles", "'UTC'"} {
		if _, err := Open(Config{Host: "h", TimeZone: tz}); err == nil {
			t.Errorf("time zone %q accepted", tz)
		}
	}
	for _, tz := range []string{"UTC", "America/Los_Angeles", "+00:00", ""} {
		if _, err := Open(Config{Host: "h", TimeZone: tz}); err != nil {
			t.Errorf("time zone %q refused: %v", tz, err)
		}
	}
}
