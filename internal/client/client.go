// Package client is a small HTTP client for the CIDP data API v1
// (/api/data/v1). It mirrors the Python SDK (cidp_sdk): bootstrap from
// the unauthenticated GET /config, OAuth2 client credentials against the
// issuer it names, ErrorInfo errors, X-Request-Id on every call, cursor paging.
// On top of that it adds what Terraform needs (TF-4): the ETag of every read,
// If-Match on writes, and an Idempotency-Key on keyed creates.
package client

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-log/tflog"
)

// BasePath is the prefix of every v1 operation.
const BasePath = "/api/data/v1"

// ForbiddenClientID is the data service's own service account; the SDK and
// this provider refuse to act as it.
const ForbiddenClientID = "portal-data-svc"

const maxBody = 32 << 20

// Config configures New.
type Config struct {
	Host         string // https://portal.example.com (no path)
	ClientID     string
	ClientSecret string
	CACertFile   string // extra PEM roots, added to the system pool
	Insecure     bool   // skip TLS verification (development only)
	Timeout      time.Duration
	UserAgent    string
	MaxRetries   int // default 4

	// RequiredVersions overrides MinServiceVersions (tests).
	RequiredVersions map[string]string
	// HTTPClient replaces the built transport (tests).
	HTTPClient *http.Client
}

// ConfigInfo is the body of GET /config.
type ConfigInfo struct {
	APIVersion      string            `json:"api_version"`
	ServiceVersion  string            `json:"service_version"`
	Issuer          string            `json:"issuer"`
	ClientID        string            `json:"client_id"`
	Audience        string            `json:"audience"`
	Capabilities    []string          `json:"capabilities"`
	ServiceVersions map[string]string `json:"service_versions"`
}

// Client talks to one data service.
type Client struct {
	base       string
	http       *http.Client
	tokens     *tokenSource
	userAgent  string
	maxRetries int
	sleep      func(context.Context, time.Duration) error

	// Info is what GET /config reported at configure time.
	Info ConfigInfo
}

// Request is one call. Path is relative to BasePath and must already be
// escaped (use P to build it).
type Request struct {
	Method  string
	Path    string
	Query   url.Values
	Body    any
	IfMatch string
	// Keyed marks an operation with x-idempotency-key: a fresh random
	// Idempotency-Key is sent and reused for every retry of this call, so a
	// retried create never creates twice. The key is random per call, not per
	// resource address: the service replays a key for 24h, so a deterministic
	// key would replay a stale answer after a destroy and re-create.
	Keyed bool
	// Once marks a create sent with an idempotent method (PUT) but without an
	// Idempotency-Key in the contract: it is never retried, since a retry after
	// a lost answer would be refused (409) or create twice.
	Once bool
}

// Response is the outcome of a successful call.
type Response struct {
	Status   int
	ETag     string
	Replayed bool
	Body     []byte
}

// New validates the configuration, reads GET /config, refuses an older
// service, and prepares the client-credentials token source. It does not
// fetch a token yet.
func New(ctx context.Context, cfg Config) (*Client, error) {
	if cfg.ClientID == "" || cfg.ClientSecret == "" {
		return nil, errors.New("client_id and client_secret are both required (OAuth2 client credentials)")
	}
	if cfg.ClientID == ForbiddenClientID {
		return nil, fmt.Errorf("client_id %q is the data service's own account and may not be used; create a service principal", ForbiddenClientID)
	}
	hostURL, err := url.Parse(strings.TrimRight(cfg.Host, "/"))
	if err != nil || hostURL.Scheme == "" || hostURL.Host == "" {
		return nil, fmt.Errorf("host %q is not an absolute URL like https://portal.example.com", cfg.Host)
	}
	if hostURL.Path != "" || hostURL.RawQuery != "" {
		return nil, fmt.Errorf("host %q must not have a path or query; the provider adds %s", cfg.Host, BasePath)
	}
	if err := CheckTransport(hostURL); err != nil {
		return nil, fmt.Errorf("host: %w", err)
	}

	hc := cfg.HTTPClient
	if hc == nil {
		hc, err = newHTTPClient(cfg)
		if err != nil {
			return nil, err
		}
	}
	ua := cfg.UserAgent
	if ua == "" {
		ua = "terraform-provider-cidp"
	}
	retries := cfg.MaxRetries
	if retries <= 0 {
		retries = 4
	}
	c := &Client{
		base:       hostURL.String(),
		http:       hc,
		userAgent:  ua,
		maxRetries: retries,
		sleep:      sleepCtx,
	}

	if _, err := c.do(ctx, Request{Method: http.MethodGet, Path: "/config"}, &c.Info, false); err != nil {
		return nil, fmt.Errorf("reading %s/config: %w", BasePath, err)
	}
	required := cfg.RequiredVersions
	if required == nil {
		required = MinServiceVersions
	}
	if err := CheckServiceVersions(c.Info.ServiceVersions, required); err != nil {
		return nil, err
	}
	if c.Info.Issuer == "" {
		return nil, errors.New("GET /config reported no issuer; cannot find the token endpoint")
	}
	issuerURL, err := url.Parse(c.Info.Issuer)
	if err != nil {
		return nil, fmt.Errorf("issuer %q: %w", c.Info.Issuer, err)
	}
	if err := CheckTransport(issuerURL); err != nil {
		return nil, fmt.Errorf("issuer: %w", err)
	}
	c.tokens = &tokenSource{
		http:         hc,
		issuer:       c.Info.Issuer,
		clientID:     cfg.ClientID,
		clientSecret: cfg.ClientSecret,
		userAgent:    ua,
		now:          time.Now,
	}
	return c, nil
}

// CheckTransport refuses plain http:// except to a loopback host: the client
// secret and bearer tokens travel over these connections.
func CheckTransport(u *url.URL) error {
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		if isLoopback(u.Hostname()) {
			return nil
		}
		return fmt.Errorf("%s uses plain http to a non-loopback host; use https", u.Redacted())
	default:
		return fmt.Errorf("%s: unsupported scheme %q", u.Redacted(), u.Scheme)
	}
}

func isLoopback(host string) bool {
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func newHTTPClient(cfg Config) (*http.Client, error) {
	tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if cfg.CACertFile != "" {
		pem, err := os.ReadFile(cfg.CACertFile)
		if err != nil {
			return nil, fmt.Errorf("ca_cert_file: %w", err)
		}
		pool, err := x509.SystemCertPool()
		if err != nil || pool == nil {
			pool = x509.NewCertPool()
		}
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("ca_cert_file %s: no PEM certificates found", cfg.CACertFile)
		}
		tlsCfg.RootCAs = pool
	}
	if cfg.Insecure {
		tlsCfg.InsecureSkipVerify = true // #nosec G402 -- explicit opt-in, warned about by the provider
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.TLSClientConfig = tlsCfg
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	return &http.Client{
		Transport: tr,
		Timeout:   timeout,
		// Like the SDK: never follow redirects (a redirect could carry the
		// Authorization header somewhere else).
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, nil
}

// P joins path segments, escaping each one: P("workspaces", ws) →
// "/workspaces/<ws>".
func P(segments ...string) string {
	var b strings.Builder
	for _, s := range segments {
		b.WriteByte('/')
		b.WriteString(url.PathEscape(s))
	}
	return b.String()
}

// Do performs an authenticated call and decodes a JSON body into out (if
// non-nil).
func (c *Client) Do(ctx context.Context, r Request, out any) (*Response, error) {
	return c.do(ctx, r, out, true)
}

// Get is Do with GET.
func (c *Client) Get(ctx context.Context, path string, out any) (*Response, error) {
	return c.Do(ctx, Request{Method: http.MethodGet, Path: path}, out)
}

func (c *Client) do(ctx context.Context, r Request, out any, auth bool) (*Response, error) {
	var payload []byte
	if r.Body != nil {
		b, err := json.Marshal(r.Body)
		if err != nil {
			return nil, fmt.Errorf("encoding request body: %w", err)
		}
		payload = b
	}
	idemKey := ""
	if r.Keyed {
		idemKey = randomHex(16)
	}
	target := c.base + BasePath + r.Path
	if len(r.Query) > 0 {
		target += "?" + r.Query.Encode()
	}

	retriedAuth := false
	for attempt := 0; ; attempt++ {
		reqID := randomHex(16)
		req, err := http.NewRequestWithContext(ctx, r.Method, target, bytes.NewReader(payload))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Accept", "application/json")
		req.Header.Set("User-Agent", c.userAgent)
		req.Header.Set("X-Request-Id", reqID)
		if payload != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if r.IfMatch != "" {
			req.Header.Set("If-Match", r.IfMatch)
		}
		if idemKey != "" {
			req.Header.Set("Idempotency-Key", idemKey)
		}
		if auth {
			tok, err := c.tokens.Token(ctx, retriedAuth)
			if err != nil {
				return nil, err
			}
			req.Header.Set("Authorization", "Bearer "+tok)
		}

		tflog.Debug(ctx, "CIDP API request", map[string]any{
			"method": r.Method, "path": BasePath + r.Path, "request_id": reqID, "attempt": attempt,
		})
		resp, err := c.http.Do(req)
		if err != nil {
			if ctx.Err() == nil && attempt < c.maxRetries && c.retryable(r) {
				if serr := c.sleep(ctx, backoff(attempt, 0)); serr != nil {
					return nil, serr
				}
				continue
			}
			return nil, fmt.Errorf("%s %s: %w", r.Method, BasePath+r.Path, err)
		}
		body, rerr := io.ReadAll(io.LimitReader(resp.Body, maxBody))
		_ = resp.Body.Close()
		if rerr != nil {
			return nil, fmt.Errorf("%s %s: reading response: %w", r.Method, BasePath+r.Path, rerr)
		}
		tflog.Debug(ctx, "CIDP API response", map[string]any{
			"method": r.Method, "path": BasePath + r.Path, "status": resp.StatusCode, "request_id": reqID,
		})

		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			res := &Response{
				Status:   resp.StatusCode,
				ETag:     resp.Header.Get("ETag"),
				Replayed: resp.Header.Get("Idempotent-Replayed") == "true",
				Body:     body,
			}
			if out != nil && len(bytes.TrimSpace(body)) > 0 {
				if err := json.Unmarshal(body, out); err != nil {
					return nil, fmt.Errorf("%s %s: decoding response: %w", r.Method, BasePath+r.Path, err)
				}
			}
			return res, nil
		}
		if resp.StatusCode >= 300 && resp.StatusCode < 400 {
			return nil, fmt.Errorf("%s %s: unexpected redirect (HTTP %d) to %q; check host",
				r.Method, BasePath+r.Path, resp.StatusCode, resp.Header.Get("Location"))
		}

		apiErr := parseError(resp.StatusCode, body, reqID)
		if resp.StatusCode == http.StatusUnauthorized && auth && !retriedAuth {
			// The token may have been revoked or rotated: refresh once.
			retriedAuth = true
			continue
		}
		if attempt < c.maxRetries && c.retryable(r) && retryableStatus(r, apiErr) {
			if serr := c.sleep(ctx, backoff(attempt, retryAfter(resp.Header.Get("Retry-After")))); serr != nil {
				return nil, serr
			}
			continue
		}
		return nil, apiErr
	}
}

// retryable: only calls that are safe to repeat. GET, PUT and DELETE are
// idempotent; a POST only when keyed (the service replays it); PATCH never
// (a retried PATCH would race its own If-Match); a Once call never.
func (c *Client) retryable(r Request) bool {
	if r.Once {
		return false
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodPut, http.MethodDelete:
		return true
	case http.MethodPost:
		return r.Keyed
	}
	return false
}

func retryableStatus(r Request, e *APIError) bool {
	switch e.Status {
	case http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	case http.StatusInternalServerError:
		return r.Method == http.MethodGet
	case http.StatusConflict:
		// The first request with this key is still running; wait for it.
		return r.Keyed && e.Code == "idempotency_in_progress"
	}
	return false
}

func retryAfter(h string) time.Duration {
	if h == "" {
		return 0
	}
	if s, err := strconv.Atoi(strings.TrimSpace(h)); err == nil && s >= 0 {
		return time.Duration(s) * time.Second
	}
	if t, err := http.ParseTime(h); err == nil {
		return time.Until(t)
	}
	return 0
}

func backoff(attempt int, hint time.Duration) time.Duration {
	d := time.Duration(500*math.Pow(2, float64(attempt))) * time.Millisecond
	if hint > d {
		d = hint
	}
	if d > 30*time.Second {
		d = 30 * time.Second
	}
	return d
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand never fails on supported platforms
	}
	return hex.EncodeToString(b)
}

// SetSleep replaces the retry sleep (tests).
func (c *Client) SetSleep(f func(context.Context, time.Duration) error) { c.sleep = f }

// Page is the v1 list envelope.
type Page[T any] struct {
	Items      []T     `json:"items"`
	NextCursor *string `json:"next_cursor"`
}

// ListAll follows next_cursor until the list ends.
func ListAll[T any](ctx context.Context, c *Client, path string, query url.Values) ([]T, error) {
	var all []T
	q := url.Values{}
	for k, v := range query {
		q[k] = v
	}
	q.Set("limit", "200")
	for page := 0; page < 10000; page++ {
		var p Page[T]
		if _, err := c.Do(ctx, Request{Method: http.MethodGet, Path: path, Query: q}, &p); err != nil {
			return nil, err
		}
		all = append(all, p.Items...)
		if p.NextCursor == nil || *p.NextCursor == "" {
			return all, nil
		}
		q.Set("cursor", *p.NextCursor)
	}
	return nil, fmt.Errorf("GET %s: too many pages", BasePath+path)
}
