// Package config reads Meet's configuration from the environment, once, at start.
package config

import (
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"net/url"
	"strings"
)

type Config struct {
	ListenAddr  string
	DatabaseURL string
	// AccessTokenPublicKey verifies the monolith's access tokens.
	AccessTokenPublicKey *rsa.PublicKey
	// MonolithURL is where the monolith's internal endpoints are reached.
	MonolithURL *url.URL
	// MonolithServiceToken is what Meet presents to them.
	MonolithServiceToken string
}

// FromEnv takes the lookup instead of calling os.LookupEnv so that a test can give it an
// environment of its own. Its errors name the variable and never show its value.
func FromEnv(lookupEnv func(name string) (string, bool)) (Config, error) {
	env := required{lookupEnv: lookupEnv}
	cfg := Config{ListenAddr: env.value("LISTEN_ADDR"), DatabaseURL: env.value("DATABASE_URL")}
	publicKeyPEM := env.value("ACCESS_TOKEN_PUBLIC_KEY")
	monolithURL := env.value("MONOLITH_URL")
	cfg.MonolithServiceToken = env.value("MONOLITH_SERVICE_TOKEN")
	if err := env.missingVariables(); err != nil {
		return Config{}, err
	}

	var err error
	if cfg.AccessTokenPublicKey, err = rsaPublicKey(publicKeyPEM); err != nil {
		return Config{}, fmt.Errorf("ACCESS_TOKEN_PUBLIC_KEY: %w", err)
	}
	if cfg.MonolithURL, err = baseURL(monolithURL); err != nil {
		return Config{}, fmt.Errorf("MONOLITH_URL: %w", err)
	}
	return cfg, nil
}

// DatabaseURLFromEnv is all that `meet migrate` needs of the environment.
func DatabaseURLFromEnv(lookupEnv func(name string) (string, bool)) (string, error) {
	env := required{lookupEnv: lookupEnv}
	databaseURL := env.value("DATABASE_URL")
	if err := env.missingVariables(); err != nil {
		return "", err
	}
	return databaseURL, nil
}

// required collects the variables that are not set, so that one start names them all.
type required struct {
	lookupEnv func(name string) (string, bool)
	missing   []string
}

func (r *required) value(name string) string {
	value, _ := r.lookupEnv(name)
	if value == "" {
		r.missing = append(r.missing, name)
	}
	return value
}

func (r *required) missingVariables() error {
	if len(r.missing) == 0 {
		return nil
	}
	return fmt.Errorf("missing required environment variables: %s", strings.Join(r.missing, ", "))
}

func rsaPublicKey(pemText string) (*rsa.PublicKey, error) {
	block, _ := pem.Decode([]byte(pemText))
	if block == nil || block.Type != "PUBLIC KEY" {
		return nil, errors.New(`must hold the key itself in PEM, beginning with "-----BEGIN PUBLIC KEY-----", not a path to it`)
	}
	key, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, errors.New("is not a public key")
	}
	rsaKey, isRSA := key.(*rsa.PublicKey)
	if !isRSA {
		return nil, errors.New("must be an RSA key: access tokens are signed with RS256")
	}
	return rsaKey, nil
}

func baseURL(text string) (*url.URL, error) {
	parsed, err := url.Parse(text)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return nil, errors.New("must be an http or https URL with a host, such as http://nginx")
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" || parsed.User != nil {
		return nil, errors.New("must be a bare address: no credentials, query or fragment")
	}
	return parsed, nil
}
