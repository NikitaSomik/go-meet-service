// Package config reads Meet's configuration from the environment, once, at start.
package config

import (
	"fmt"
	"strings"
)

type Config struct {
	ListenAddr  string
	DatabaseURL string
}

// FromEnv takes the lookup instead of calling os.LookupEnv so that a test can give it an
// environment of its own.
func FromEnv(lookupEnv func(name string) (string, bool)) (Config, error) {
	var missing []string
	required := func(name string) string {
		value, _ := lookupEnv(name)
		if value == "" {
			missing = append(missing, name)
		}
		return value
	}

	cfg := Config{
		ListenAddr:  required("LISTEN_ADDR"),
		DatabaseURL: required("DATABASE_URL"),
	}
	if len(missing) > 0 {
		return Config{}, fmt.Errorf("missing required environment variables: %s", strings.Join(missing, ", "))
	}
	return cfg, nil
}
