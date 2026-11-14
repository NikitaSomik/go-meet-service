package main

import (
	"io"
	"strings"
	"testing"
)

func TestRunStopsAtStartWhenAVariableIsMissing(t *testing.T) {
	t.Parallel()

	lookupEnv := func(name string) (string, bool) {
		if name == "LISTEN_ADDR" {
			return "127.0.0.1:0", true
		}
		return "", false
	}

	err := run(t.Context(), lookupEnv, io.Discard)
	if err == nil {
		t.Fatal("run returned no error")
	}
	if !strings.Contains(err.Error(), "DATABASE_URL") {
		t.Errorf("got %q, want it to name DATABASE_URL", err)
	}
}

func TestRunStopsAtStartWhenTheDatabaseURLIsNotOne(t *testing.T) {
	t.Parallel()

	lookupEnv := func(name string) (string, bool) {
		switch name {
		case "LISTEN_ADDR":
			return "127.0.0.1:0", true
		case "DATABASE_URL":
			return "postgres://meet:secret@db:not-a-port/meet", true
		}
		return "", false
	}

	err := run(t.Context(), lookupEnv, io.Discard)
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
