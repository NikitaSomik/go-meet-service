package config_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"maps"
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

// complete is an environment Meet starts with; a test changes the one variable it is about.
func complete(t *testing.T, changed map[string]string) map[string]string {
	t.Helper()

	env := map[string]string{
		"LISTEN_ADDR":             ":8080",
		"DATABASE_URL":            "postgres://meet:secret@db:5432/meet",
		"ACCESS_TOKEN_PUBLIC_KEY": publicKeyPEM(t, &newRSAKey(t).PublicKey),
		"MONOLITH_URL":            "http://nginx",
		"MONOLITH_SERVICE_TOKEN":  "meet-service-token-for-tests",
		"LIVEKIT_URL":             "http://livekit:7880",
		"LIVEKIT_PUBLIC_URL":      "wss://livekit.example.com",
		"LIVEKIT_API_KEY":         "meet-api-key-for-tests",
		"LIVEKIT_API_SECRET":      "meet-api-secret-for-tests",
		"APPLICATION_ORIGIN":      "https://app.example.com",
		"RABBITMQ_URL":            "amqp://meet:meet-broker-password-for-tests@rabbitmq:5672/%2f",
		"ACCESS_SIGNALS_EXCHANGE": "access_signals",
		"TRANSCRIPT_URL":          "http://transcript:8080",
		"RECORDINGS_TOKEN":        "recordings-token-for-tests",
	}
	maps.Copy(env, changed)
	return env
}

func without(env map[string]string, names ...string) map[string]string {
	for _, name := range names {
		delete(env, name)
	}
	return env
}

func newRSAKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate a key: %v", err)
	}
	return key
}

func publicKeyPEM(t *testing.T, key any) string {
	t.Helper()

	der, err := x509.MarshalPKIXPublicKey(key)
	if err != nil {
		t.Fatalf("encode the public key: %v", err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
}

func TestFromEnvReadsEveryVariable(t *testing.T) {
	key := newRSAKey(t)

	cfg, err := config.FromEnv(lookupIn(complete(t, map[string]string{
		"ACCESS_TOKEN_PUBLIC_KEY": publicKeyPEM(t, &key.PublicKey),
	})))
	if err != nil {
		t.Fatalf("FromEnv: %v", err)
	}

	if cfg.ListenAddr != ":8080" {
		t.Errorf("got ListenAddr %q, want :8080", cfg.ListenAddr)
	}
	if cfg.DatabaseURL != "postgres://meet:secret@db:5432/meet" {
		t.Errorf("got DatabaseURL %q", cfg.DatabaseURL)
	}
	if !key.PublicKey.Equal(cfg.AccessTokenPublicKey) {
		t.Error("got another access token public key than the one in the environment")
	}
	if got := cfg.MonolithURL.String(); got != "http://nginx" {
		t.Errorf("got MonolithURL %q, want http://nginx", got)
	}
	if cfg.MonolithServiceToken != "meet-service-token-for-tests" {
		t.Errorf("got MonolithServiceToken %q", cfg.MonolithServiceToken)
	}
	if got := cfg.LiveKitURL.String(); got != "http://livekit:7880" {
		t.Errorf("got LiveKitURL %q, want http://livekit:7880", got)
	}
	if got := cfg.LiveKitPublicURL.String(); got != "wss://livekit.example.com" {
		t.Errorf("got LiveKitPublicURL %q, want wss://livekit.example.com", got)
	}
	if cfg.LiveKitAPIKey != "meet-api-key-for-tests" || cfg.LiveKitAPISecret != "meet-api-secret-for-tests" {
		t.Errorf("got LiveKit's key %q and a secret that is not the one in the environment, or neither", cfg.LiveKitAPIKey)
	}
	if cfg.ApplicationOrigin != "https://app.example.com" {
		t.Errorf("got ApplicationOrigin %q, want https://app.example.com", cfg.ApplicationOrigin)
	}
	if cfg.RabbitMQURL != "amqp://meet:meet-broker-password-for-tests@rabbitmq:5672/%2f" {
		t.Error("got another RabbitMQURL than the one in the environment")
	}
	if cfg.AccessSignalsExchange != "access_signals" {
		t.Errorf("got AccessSignalsExchange %q, want access_signals", cfg.AccessSignalsExchange)
	}
	if got := cfg.TranscriptURL; got == nil || got.String() != "http://transcript:8080" {
		t.Errorf("got TranscriptURL %v, want http://transcript:8080", got)
	}
	if cfg.RecordingsToken != "recordings-token-for-tests" {
		t.Error("got another RecordingsToken than the one in the environment")
	}
}

func TestFromEnvTakesTheApplicationsOriginAsABrowserWritesIt(t *testing.T) {
	cases := map[string]struct {
		value string
		want  string
	}{
		"with a port":       {"http://localhost:8080", "http://localhost:8080"},
		"in capitals":       {"HTTPS://App.Example.COM", "https://app.example.com"},
		"with a bare slash": {"https://app.example.com/", "https://app.example.com"},
		"with https's port": {"https://app.example.com:443", "https://app.example.com"},
		"with http's port":  {"http://localhost:80", "http://localhost"},
		"with https on 80":  {"https://app.example.com:80", "https://app.example.com:80"},
		"with a port written with a leading zero": {"https://app.example.com:0443", "https://app.example.com"},
		"with another port with a leading zero":   {"http://localhost:08080", "http://localhost:8080"},
		"an IPv6 address written out":             {"http://[0:0:0:0:0:0:0:1]:8080", "http://[::1]:8080"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			cfg, err := config.FromEnv(lookupIn(complete(t, map[string]string{"APPLICATION_ORIGIN": tc.value})))
			if err != nil {
				t.Fatalf("FromEnv: %v", err)
			}
			if cfg.ApplicationOrigin != tc.want {
				t.Errorf("got ApplicationOrigin %q, want %q", cfg.ApplicationOrigin, tc.want)
			}
		})
	}
}

func TestFromEnvTakesRabbitMQOverTLSAndWithoutAVirtualHost(t *testing.T) {
	for _, value := range []string{"amqps://meet:meet-broker-password-for-tests@rabbitmq.example.com", "amqp://rabbitmq"} {
		t.Run(value, func(t *testing.T) {
			cfg, err := config.FromEnv(lookupIn(complete(t, map[string]string{"RABBITMQ_URL": value})))
			if err != nil {
				t.Fatalf("FromEnv: %v", err)
			}
			if cfg.RabbitMQURL != value {
				t.Error("got another RabbitMQURL than the one in the environment")
			}
		})
	}
}

func TestFromEnvRefusesAValueThatIsNotWhatItsVariableHolds(t *testing.T) {
	ecdsaKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate a key: %v", err)
	}
	privateKey := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(newRSAKey(t))}))

	cases := map[string]struct {
		variable string
		value    string
	}{
		"a public key that is not PEM":         {"ACCESS_TOKEN_PUBLIC_KEY", "config/jwt/public.pem"},
		"a public key that is not RSA":         {"ACCESS_TOKEN_PUBLIC_KEY", publicKeyPEM(t, &ecdsaKey.PublicKey)},
		"a private key in place of the public": {"ACCESS_TOKEN_PUBLIC_KEY", privateKey},
		"a monolith URL without a scheme":      {"MONOLITH_URL", "nginx:8080"},
		"a monolith URL without a host":        {"MONOLITH_URL", "http://"},
		"a monolith URL of another scheme":     {"MONOLITH_URL", "ftp://nginx"},
		"a monolith URL with a query":          {"MONOLITH_URL", "http://nginx?token=meet-service-token-for-tests"},
		"a LiveKit URL without a scheme":       {"LIVEKIT_URL", "livekit:7880"},
		"a LiveKit URL for a browser":          {"LIVEKIT_URL", "ws://livekit:7880"},
		"a LiveKit URL with credentials":       {"LIVEKIT_URL", "http://meet-api-key-for-tests:meet-api-secret-for-tests@livekit:7880"},
		"a public LiveKit URL without a host":  {"LIVEKIT_PUBLIC_URL", "wss://"},
		"a public LiveKit URL not a websocket": {"LIVEKIT_PUBLIC_URL", "https://livekit.example.com"},
		"a public LiveKit URL with a query":    {"LIVEKIT_PUBLIC_URL", "wss://livekit.example.com?access_token=meet-api-secret-for-tests"},
		"an origin without a scheme":           {"APPLICATION_ORIGIN", "app.example.com"},
		"an origin of another scheme":          {"APPLICATION_ORIGIN", "ws://app.example.com"},
		"an origin with a path":                {"APPLICATION_ORIGIN", "https://app.example.com/meetings"},
		"an origin with a query":               {"APPLICATION_ORIGIN", "https://app.example.com?from=meet"},
		"an origin that is a pattern":          {"APPLICATION_ORIGIN", "https://*.example.com"},
		"an origin of an IPv4-mapped address":  {"APPLICATION_ORIGIN", "http://[::ffff:7f00:1]:8080"},
		"an origin with a port out of range":   {"APPLICATION_ORIGIN", "https://app.example.com:65536"},
		"a Transcript URL without a scheme":    {"TRANSCRIPT_URL", "transcript:8080"},
		"a Transcript URL with credentials":    {"TRANSCRIPT_URL", "http://meet:recordings-token-for-tests@transcript:8080"},
		"a RabbitMQ URL without a scheme":      {"RABBITMQ_URL", "meet:meet-broker-password-for-tests@rabbitmq:5672"},
		"a RabbitMQ URL of another scheme":     {"RABBITMQ_URL", "http://meet:meet-broker-password-for-tests@rabbitmq:5672"},
		"a RabbitMQ URL without a host":        {"RABBITMQ_URL", "amqp://meet:meet-broker-password-for-tests@"},
		"a RabbitMQ URL with a query":          {"RABBITMQ_URL", "amqp://meet:meet-broker-password-for-tests@rabbitmq?heartbeat=0"},
		"a RabbitMQ URL with a fragment":       {"RABBITMQ_URL", "amqp://meet:meet-broker-password-for-tests@rabbitmq#signals"},
		"a RabbitMQ URL that does not parse":   {"RABBITMQ_URL", "amqp://meet:meet-broker-password-for-tests@rabbitmq:port"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := config.FromEnv(lookupIn(complete(t, map[string]string{tc.variable: tc.value})))
			if err == nil {
				t.Fatal("got no error")
			}
			if !strings.Contains(err.Error(), tc.variable) {
				t.Errorf("got %q, want it to name %s", err, tc.variable)
			}
			if strings.Contains(err.Error(), "PRIVATE KEY") || strings.Contains(err.Error(), "meet-service-token-for-tests") ||
				strings.Contains(err.Error(), "meet-api-secret-for-tests") || strings.Contains(err.Error(), "meet-broker-password-for-tests") ||
				strings.Contains(err.Error(), "recordings-token-for-tests") {
				t.Errorf("got %q, which shows a secret", err)
			}
		})
	}
}

func TestDatabaseURLFromEnvNeedsOnlyTheDatabaseURL(t *testing.T) {
	got, err := config.DatabaseURLFromEnv(lookupIn(map[string]string{"DATABASE_URL": "postgres://meet:secret@db:5432/meet"}))
	if err != nil {
		t.Fatalf("DatabaseURLFromEnv: %v", err)
	}
	if got != "postgres://meet:secret@db:5432/meet" {
		t.Errorf("got %q", got)
	}

	_, err = config.DatabaseURLFromEnv(lookupIn(map[string]string{}))
	if err == nil || !strings.Contains(err.Error(), "missing required environment variables: DATABASE_URL") {
		t.Errorf("got %v, want it to name DATABASE_URL as missing", err)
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
		"each of the monolith's": {
			env:  map[string]string{"LISTEN_ADDR": ":8080", "DATABASE_URL": "postgres://meet@db/meet"},
			want: "missing required environment variables: ACCESS_TOKEN_PUBLIC_KEY, MONOLITH_URL, MONOLITH_SERVICE_TOKEN",
		},
		"each of LiveKit's": {
			env: map[string]string{
				"LISTEN_ADDR": ":8080", "DATABASE_URL": "postgres://meet@db/meet", "ACCESS_TOKEN_PUBLIC_KEY": "a key",
				"MONOLITH_URL": "http://nginx", "MONOLITH_SERVICE_TOKEN": "meet-service-token-for-tests",
			},
			want: "missing required environment variables: LIVEKIT_URL, LIVEKIT_PUBLIC_URL, LIVEKIT_API_KEY, LIVEKIT_API_SECRET",
		},
		"the application's origin": {
			env: map[string]string{
				"LISTEN_ADDR": ":8080", "DATABASE_URL": "postgres://meet@db/meet", "ACCESS_TOKEN_PUBLIC_KEY": "a key",
				"MONOLITH_URL": "http://nginx", "MONOLITH_SERVICE_TOKEN": "meet-service-token-for-tests",
				"LIVEKIT_URL": "http://livekit:7880", "LIVEKIT_PUBLIC_URL": "wss://livekit.example.com",
				"LIVEKIT_API_KEY": "meet-api-key-for-tests", "LIVEKIT_API_SECRET": "meet-api-secret-for-tests",
			},
			want: "missing required environment variables: APPLICATION_ORIGIN",
		},
		"each of the signals'": {
			env: map[string]string{
				"LISTEN_ADDR": ":8080", "DATABASE_URL": "postgres://meet@db/meet", "ACCESS_TOKEN_PUBLIC_KEY": "a key",
				"MONOLITH_URL": "http://nginx", "MONOLITH_SERVICE_TOKEN": "meet-service-token-for-tests",
				"LIVEKIT_URL": "http://livekit:7880", "LIVEKIT_PUBLIC_URL": "wss://livekit.example.com",
				"LIVEKIT_API_KEY": "meet-api-key-for-tests", "LIVEKIT_API_SECRET": "meet-api-secret-for-tests",
				"APPLICATION_ORIGIN": "https://app.example.com",
			},
			want: "missing required environment variables: RABBITMQ_URL, ACCESS_SIGNALS_EXCHANGE",
		},
		"each of Transcript's": {
			env:  without(complete(t, nil), "TRANSCRIPT_URL", "RECORDINGS_TOKEN"),
			want: "missing required environment variables: TRANSCRIPT_URL, RECORDINGS_TOKEN",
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
