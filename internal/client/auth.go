package client

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// tokenSkew is how long before expiry a cached token is refreshed.
const tokenSkew = 30 * time.Second

// tokenSource runs the OAuth2 client-credentials grant (TF-3) against the
// deployment's Keycloak. The token endpoint is discovered from the issuer
// that GET /config reports; the provider never accepts a username/password.
type tokenSource struct {
	http         *http.Client
	issuer       string
	clientID     string
	clientSecret string
	userAgent    string

	mu            sync.Mutex
	tokenEndpoint string
	token         string
	expires       time.Time
	now           func() time.Time
}

type tokenResponse struct {
	AccessToken string `json:"access_token"`
	ExpiresIn   int    `json:"expires_in"`
	TokenType   string `json:"token_type"`
	Error       string `json:"error"`
	ErrorDesc   string `json:"error_description"`
}

// Token returns a cached access token, fetching a new one when it is about to
// expire or when force is set (after a 401).
func (t *tokenSource) Token(ctx context.Context, force bool) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !force && t.token != "" && t.now().Before(t.expires) {
		return t.token, nil
	}
	if t.tokenEndpoint == "" {
		ep, err := t.discover(ctx)
		if err != nil {
			return "", err
		}
		t.tokenEndpoint = ep
	}

	form := url.Values{
		"grant_type":    {"client_credentials"},
		"client_id":     {t.clientID},
		"client_secret": {t.clientSecret},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.tokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", t.userAgent)
	resp, err := t.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("token request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))

	var tr tokenResponse
	_ = json.Unmarshal(body, &tr)
	if resp.StatusCode != http.StatusOK || tr.AccessToken == "" {
		// Never echo the body wholesale: it is the identity provider's, not ours.
		msg := tr.Error
		if tr.ErrorDesc != "" {
			msg += ": " + tr.ErrorDesc
		}
		if msg == "" {
			msg = "no access_token in the response"
		}
		return "", fmt.Errorf("%w: client-credentials grant for client %q refused (HTTP %d): %s",
			ErrUnauthenticated, t.clientID, resp.StatusCode, msg)
	}
	ttl := time.Duration(tr.ExpiresIn) * time.Second
	if ttl <= 0 {
		ttl = 300 * time.Second
	}
	t.token = tr.AccessToken
	t.expires = t.now().Add(ttl - tokenSkew)
	return t.token, nil
}

func (t *tokenSource) discover(ctx context.Context) (string, error) {
	wk := strings.TrimRight(t.issuer, "/") + "/.well-known/openid-configuration"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, wk, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", t.userAgent)
	resp, err := t.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("OIDC discovery at %s: %w", wk, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("OIDC discovery at %s: HTTP %d", wk, resp.StatusCode)
	}
	var doc struct {
		TokenEndpoint string `json:"token_endpoint"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&doc); err != nil {
		return "", fmt.Errorf("OIDC discovery at %s: %w", wk, err)
	}
	if doc.TokenEndpoint == "" {
		return "", fmt.Errorf("OIDC discovery at %s: no token_endpoint", wk)
	}
	u, err := url.Parse(doc.TokenEndpoint)
	if err != nil {
		return "", fmt.Errorf("token endpoint %q: %w", doc.TokenEndpoint, err)
	}
	// The client secret is posted here: refuse plain HTTP off-host.
	if err := CheckTransport(u); err != nil {
		return "", fmt.Errorf("token endpoint: %w", err)
	}
	return doc.TokenEndpoint, nil
}
