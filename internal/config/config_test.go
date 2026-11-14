package config_test

import (
	"strings"
	"testing"

	"github.com/nikitasomik/go-meet-service/internal/config"
)

func lookupIn(env map[string]string) func(string) (string, bool) {
	return func(name string) (string, bool) {
		value, ok := env[name]
		return value, ok
	}
}

func TestFromEnvReadsEveryVariable(t *testing.T) {
	cfg, err := config.FromEnv(lookupIn(map[string]string{
		"LISTEN_ADDR":  ":8080",
		"DATABASE_URL": "postgres://meet:secret@db:5432/meet",
	}))
	if err != nil {
		t.Fatalf("FromEnv: %v", err)
	}

	want := config.Config{ListenAddr: ":8080", DatabaseURL: "postgres://meet:secret@db:5432/meet"}
	if cfg != want {
		t.Errorf("got %+v, want %+v", cfg, want)
	}
}

func TestFromEnvRefusesAMissingVariableByName(t *testing.T) {
	cases := map[string]struct {
		env  map[string]string
		want string
	}{
		"not set": {
			env:  map[string]string{"LISTEN_ADDR": ":8080"},
			want: "missing required environment variables: DATABASE_URL",
		},
		"set but empty": {
			env:  map[string]string{"LISTEN_ADDR": "", "DATABASE_URL": "postgres://meet@db/meet"},
			want: "missing required environment variables: LISTEN_ADDR",
		},
		"several at once": {
			env:  map[string]string{},
			want: "missing required environment variables: LISTEN_ADDR, DATABASE_URL",
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := config.FromEnv(lookupIn(tc.env))
			if err == nil {
				t.Fatal("got no error")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("got %q, want it to contain %q", err, tc.want)
			}
		})
	}
}
