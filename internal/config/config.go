// Package config reads Meet's configuration from the environment, once, at start.
package config

import (
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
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
	// LiveKitURL is where Meet reaches LiveKit's API.
	LiveKitURL *url.URL
	// LiveKitPublicURL is where a browser reaches LiveKit, which a member who joins is told.
	LiveKitPublicURL *url.URL
	LiveKitAPIKey    string
	LiveKitAPISecret string
	// ApplicationOrigin is the origin of the pages that call Meet from a browser, as the
	// browser writes it in the Origin header.
	ApplicationOrigin string
	// RabbitMQURL is where the monolith's signals are read, credentials included.
	RabbitMQURL string
	// AccessSignalsExchange is the fanout exchange the monolith sends its signals to.
	AccessSignalsExchange string
	// TranscriptURL is where Transcript's internal endpoints are reached.
	TranscriptURL *url.URL
	// RecordingsToken is what Meet presents to them.
	RecordingsToken string
}

// FromEnv takes the lookup instead of calling os.LookupEnv so that a test can give it an
// environment of its own. Its errors name the variable and never show its value.
func FromEnv(lookupEnv func(name string) (string, bool)) (Config, error) {
	env := required{lookupEnv: lookupEnv}
	cfg := Config{ListenAddr: env.value("LISTEN_ADDR"), DatabaseURL: env.value("DATABASE_URL")}
	publicKeyPEM := env.value("ACCESS_TOKEN_PUBLIC_KEY")
	monolithURL := env.value("MONOLITH_URL")
	cfg.MonolithServiceToken = env.value("MONOLITH_SERVICE_TOKEN")
	liveKitURL := env.value("LIVEKIT_URL")
	liveKitPublicURL := env.value("LIVEKIT_PUBLIC_URL")
	cfg.LiveKitAPIKey = env.value("LIVEKIT_API_KEY")
	cfg.LiveKitAPISecret = env.value("LIVEKIT_API_SECRET")
	applicationOrigin := env.value("APPLICATION_ORIGIN")
	cfg.RabbitMQURL = env.value("RABBITMQ_URL")
	cfg.AccessSignalsExchange = env.value("ACCESS_SIGNALS_EXCHANGE")
	transcriptURL := env.value("TRANSCRIPT_URL")
	cfg.RecordingsToken = env.value("RECORDINGS_TOKEN")
	if err := env.missingVariables(); err != nil {
		return Config{}, err
	}

	var err error
	if cfg.AccessTokenPublicKey, err = rsaPublicKey(publicKeyPEM); err != nil {
		return Config{}, fmt.Errorf("ACCESS_TOKEN_PUBLIC_KEY: %w", err)
	}
	if cfg.MonolithURL, err = httpURL(monolithURL); err != nil {
		return Config{}, fmt.Errorf("MONOLITH_URL: %w", err)
	}
	if cfg.LiveKitURL, err = httpURL(liveKitURL); err != nil {
		return Config{}, fmt.Errorf("LIVEKIT_URL: %w", err)
	}
	if cfg.LiveKitPublicURL, err = webSocketURL(liveKitPublicURL); err != nil {
		return Config{}, fmt.Errorf("LIVEKIT_PUBLIC_URL: %w", err)
	}
	if cfg.ApplicationOrigin, err = webOrigin(applicationOrigin); err != nil {
		return Config{}, fmt.Errorf("APPLICATION_ORIGIN: %w", err)
	}
	if err := checkRabbitMQURL(cfg.RabbitMQURL); err != nil {
		return Config{}, fmt.Errorf("RABBITMQ_URL: %w", err)
	}
	if cfg.TranscriptURL, err = httpURL(transcriptURL); err != nil {
		return Config{}, fmt.Errorf("TRANSCRIPT_URL: %w", err)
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

func httpURL(text string) (*url.URL, error) {
	return bareURL(text, []string{"http", "https"}, "an http or https URL with a host, such as http://nginx")
}

func webSocketURL(text string) (*url.URL, error) {
	return bareURL(text, []string{"ws", "wss"}, "a ws or wss URL with a host, such as wss://livekit.example.com")
}

// webOrigin is the origin as a browser writes it in the Origin header: the scheme and the
// host in lower case, the port only when it is not the scheme's default, nothing after them.
func webOrigin(text string) (string, error) {
	const mustBe = "an origin: http or https and a host, with no path, such as https://app.example.com"
	parsed, err := bareURL(text, []string{"http", "https"}, mustBe)
	if err != nil {
		return "", err
	}
	if (parsed.Path != "" && parsed.Path != "/") || !isHostOfAnOrigin(parsed.Host) {
		return "", errors.New("must be " + mustBe)
	}
	scheme := strings.ToLower(parsed.Scheme)
	host := strings.ToLower(parsed.Hostname())
	if address, err := netip.ParseAddr(host); err == nil && address.Is6() {
		// Go writes the IPv4 part of a mapped address in dots, a browser in hex; no
		// application is served from one, so it is refused instead of translated.
		if address.Is4In6() {
			return "", errors.New("must be " + mustBe)
		}
		host = "[" + address.String() + "]"
	}
	if parsed.Port() == "" {
		return scheme + "://" + host, nil
	}
	port, err := strconv.ParseUint(parsed.Port(), 10, 16)
	if err != nil {
		return "", errors.New("must be " + mustBe)
	}
	defaultPort := map[string]uint64{"http": 80, "https": 443}[scheme]
	if port == defaultPort {
		return scheme + "://" + host, nil
	}
	return scheme + "://" + host + ":" + strconv.FormatUint(port, 10), nil
}

// isHostOfAnOrigin refuses a pattern such as *.example.com, which no browser sends.
func isHostOfAnOrigin(host string) bool {
	return !strings.ContainsFunc(host, func(r rune) bool {
		isLetterOrDigit := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
		return !isLetterOrDigit && !strings.ContainsRune(".-:[]", r)
	})
}

// checkRabbitMQURL refuses what is not a RabbitMQ address. Unlike bareURL it takes
// credentials, which RabbitMQ's client reads from the URL, and like it never repeats the
// value in its error.
func checkRabbitMQURL(text string) error {
	const mustBe = "must be an amqp or amqps URL with a host and no query or fragment, such as amqps://rabbitmq.example.com:5671/%2f with Meet's user and password before the host"
	parsed, err := url.Parse(text)
	if err != nil || (parsed.Scheme != "amqp" && parsed.Scheme != "amqps") || parsed.Host == "" {
		return errors.New(mustBe)
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" || parsed.ForceQuery {
		return errors.New(mustBe)
	}
	return nil
}

// bareURL never repeats the value in its error: a URL may carry credentials. mustBe
// finishes the error's "must be …".
func bareURL(text string, schemes []string, mustBe string) (*url.URL, error) {
	parsed, err := url.Parse(text)
	if err != nil || !slices.Contains(schemes, parsed.Scheme) || parsed.Host == "" {
		return nil, errors.New("must be " + mustBe)
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" || parsed.User != nil {
		return nil, errors.New("must be a bare address: no credentials, query or fragment")
	}
	return parsed, nil
}
