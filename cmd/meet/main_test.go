package main

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

func serving() []string { return []string{} }

func TestRunStopsAtStartWhenAVariableIsMissing(t *testing.T) {
	t.Parallel()

	lookupEnv := func(name string) (string, bool) {
		if name == "LISTEN_ADDR" {
			return "127.0.0.1:0", true
		}
		return "", false
	}

	err := run(t.Context(), serving(), lookupEnv, io.Discard)
	if err == nil {
		t.Fatal("run returned no error")
	}
	if !strings.Contains(err.Error(), "DATABASE_URL") {
		t.Errorf("got %q, want it to name DATABASE_URL", err)
	}
}

func TestRunStopsAtStartWhenTheDatabaseURLIsNotOne(t *testing.T) {
	t.Parallel()

	publicKey := accessTokenPublicKeyPEM(t)
	lookupEnv := func(name string) (string, bool) {
		switch name {
		case "LISTEN_ADDR":
			return "127.0.0.1:0", true
		case "DATABASE_URL":
			return "postgres://meet:secret@db:not-a-port/meet", true
		case "ACCESS_TOKEN_PUBLIC_KEY":
			return publicKey, true
		case "MONOLITH_URL":
			return "http://nginx", true
		case "MONOLITH_SERVICE_TOKEN":
			return "meet-service-token-for-tests", true
		case "LIVEKIT_URL":
			return "http://livekit:7880", true
		case "LIVEKIT_PUBLIC_URL":
			return "ws://127.0.0.1:7880", true
		case "LIVEKIT_API_KEY":
			return "meet-api-key-for-tests", true
		case "LIVEKIT_API_SECRET":
			return "meet-api-secret-for-tests", true
		case "APPLICATION_ORIGIN":
			return "http://localhost", true
		case "RABBITMQ_URL":
			return "amqp://guest:guest@rabbitmq:5672/%2f", true
		case "ACCESS_SIGNALS_EXCHANGE":
			return "access_signals", true
		case "TRANSCRIPT_URL":
			return "http://transcript:8080", true
		case "RECORDINGS_TOKEN":
			return "recordings-token-for-tests", true
		}
		return "", false
	}

	err := run(t.Context(), serving(), lookupEnv, io.Discard)
	if err == nil {
		t.Fatal("run returned no error")
	}
	if !strings.Contains(err.Error(), "DATABASE_URL") {
		t.Errorf("got %q, want it to name DATABASE_URL", err)
	}
	if strings.Contains(err.Error(), "secret") {
		t.Errorf("got %q, which shows the password", err)
	}
}

func TestRunRefusesACommandItDoesNotHave(t *testing.T) {
	t.Parallel()

	for name, command := range map[string][]string{
		"an unknown command":       {"serve"},
		"migrate with an argument": {"migrate", "down"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			err := run(t.Context(), command, func(string) (string, bool) { return "", false }, io.Discard)
			if err == nil {
				t.Fatal("run returned no error")
			}
			if !strings.Contains(err.Error(), "unknown command") || !strings.Contains(err.Error(), command[0]) {
				t.Errorf("got %q, want it to call %q an unknown command", err, command[0])
			}
		})
	}
}

func TestMigrateNeedsOnlyTheDatabaseURLAndNamesItWhenMissing(t *testing.T) {
	t.Parallel()

	err := run(t.Context(), []string{"migrate"}, func(string) (string, bool) { return "", false }, io.Discard)
	if err == nil {
		t.Fatal("run returned no error")
	}
	if got := err.Error(); got != "missing required environment variables: DATABASE_URL" {
		t.Errorf("got %q, want only DATABASE_URL named as missing", got)
	}
}

func TestMigrateCreatesTheMeetingsTableAndChangesNothingTheSecondTime(t *testing.T) {
	t.Parallel()

	databaseURL := os.Getenv("TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Fatal("TEST_DATABASE_URL is not set: run `make up` and `make test`")
	}
	lookupEnv := func(name string) (string, bool) {
		if name == "DATABASE_URL" {
			return databaseURL, true
		}
		return "", false
	}

	for _, attempt := range []string{"first", "second"} {
		var logs bytes.Buffer
		if err := run(t.Context(), []string{"migrate"}, lookupEnv, &logs); err != nil {
			t.Fatalf("the %s migrate: %v", attempt, err)
		}
		if !strings.Contains(logs.String(), "the database is at the newest migration") {
			t.Errorf("the %s migrate logged %q, want it to say where the database is", attempt, logs.String())
		}
	}

	db, err := pgx.Connect(t.Context(), databaseURL)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = db.Close(t.Context()) })
	var exists bool
	if err := db.QueryRow(t.Context(), `SELECT to_regclass('public.meetings') IS NOT NULL`).Scan(&exists); err != nil {
		t.Fatalf("look for the table: %v", err)
	}
	if !exists {
		t.Error("the meetings table does not exist after migrate")
	}
}

func accessTokenPublicKeyPEM(t *testing.T) string {
	t.Helper()

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate a key: %v", err)
	}
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatalf("encode the public key: %v", err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
}
