package client_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/sovereign-data/terraform-provider-cidp/internal/client"
	"github.com/sovereign-data/terraform-provider-cidp/internal/fake"
)

func newClient(t *testing.T, srv *fake.Server) *client.Client {
	t.Helper()
	c, err := client.New(context.Background(), client.Config{
		Host: srv.URL, ClientID: fake.ClientID, ClientSecret: fake.ClientSecret,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	c.SetSleep(func(context.Context, time.Duration) error { return nil })
	return c
}

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"1.11", "1.6", 1}, {"1.6", "1.11", -1}, {"1.5", "1.5", 0}, {"2", "1.99", 1}, {"1.5.0", "1.5", 0},
	}
	for _, c := range cases {
		got, err := client.CompareVersions(c.a, c.b)
		if err != nil || got != c.want {
			t.Errorf("CompareVersions(%s,%s)=%d,%v want %d", c.a, c.b, got, err, c.want)
		}
	}
	if _, err := client.CompareVersions("1.x", "1"); err == nil {
		t.Error("want error for non-numeric version")
	}
}

// TF2-1: an older service is refused, naming its version.
func TestOlderServiceRefused(t *testing.T) {
	srv := fake.New()
	defer srv.Close()
	srv.ServiceVersions["catalog"] = "1.13"
	delete(srv.ServiceVersions, "jobs")
	_, err := client.New(context.Background(), client.Config{Host: srv.URL, ClientID: fake.ClientID, ClientSecret: fake.ClientSecret})
	if err == nil {
		t.Fatal("want refusal")
	}
	for _, want := range []string{"catalog: service has 1.13, provider needs >= 1.14", "jobs: not reported"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err, want)
		}
	}
}

// TF3-1: client credentials only; the service account and bad secrets fail.
func TestAuth(t *testing.T) {
	srv := fake.New()
	defer srv.Close()
	ctx := context.Background()

	if _, err := client.New(ctx, client.Config{Host: srv.URL, ClientID: client.ForbiddenClientID, ClientSecret: "x"}); err == nil {
		t.Error("portal-data-svc must be refused")
	}
	if _, err := client.New(ctx, client.Config{Host: srv.URL, ClientID: fake.ClientID}); err == nil {
		t.Error("missing secret must be refused")
	}
	bad, err := client.New(ctx, client.Config{Host: srv.URL, ClientID: fake.ClientID, ClientSecret: "wrong"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := bad.GetWorkspace(ctx, "x"); !errors.Is(err, client.ErrUnauthenticated) {
		t.Errorf("want ErrUnauthenticated, got %v", err)
	}
	c := newClient(t, srv)
	if _, _, err := c.GetWorkspace(ctx, "x"); !client.IsNotFound(err) {
		t.Errorf("want 404 with a good token, got %v", err)
	}
}

func TestTransportRefusesPlainHTTP(t *testing.T) {
	_, err := client.New(context.Background(), client.Config{Host: "http://portal.example.com", ClientID: "a", ClientSecret: "b"})
	if err == nil || !strings.Contains(err.Error(), "plain http") {
		t.Fatalf("want plain-http refusal, got %v", err)
	}
	_, err = client.New(context.Background(), client.Config{Host: "https://portal.example.com/api", ClientID: "a", ClientSecret: "b"})
	if err == nil || !strings.Contains(err.Error(), "path") {
		t.Fatalf("want path refusal, got %v", err)
	}
}

// TF4-1 (client half): a keyed create retried after a dropped answer is
// replayed, not created twice.
func TestKeyedCreateRetryCreatesOnce(t *testing.T) {
	srv := fake.New()
	defer srv.Close()
	c := newClient(t, srv)
	srv.FailAfterCommitOnce = true

	ws, r, err := c.CreateWorkspace(context.Background(), client.WorkspaceCreate{Slug: "sales", DisplayName: "Sales", ViewerGroups: []string{"g"}})
	if err != nil {
		t.Fatal(err)
	}
	if ws.Slug != "sales" || !r.Replayed {
		t.Errorf("want replayed create of sales, got %+v replayed=%v", ws, r.Replayed)
	}
	if n := srv.Creates["/workspaces"]; n != 1 {
		t.Errorf("created %d times, want 1", n)
	}
}

func TestUnkeyedCreateNotRetried(t *testing.T) {
	srv := fake.New()
	defer srv.Close()
	c := newClient(t, srv)
	ctx := context.Background()
	if _, _, err := c.CreateWorkspace(ctx, client.WorkspaceCreate{Slug: "w", DisplayName: "W", ViewerGroups: []string{}}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.CreateSchema(ctx, "w", "w", client.SchemaCreate{Name: "s"}); err != nil {
		t.Fatal(err)
	}
	srv.FailAfterCommitOnce = true // only affects keyed calls in the fake
	if _, _, err := c.CreateVolume(ctx, "w", "w", "s", client.VolumeCreate{Name: "v"}); err != nil {
		t.Fatal(err)
	}
	if n := srv.Creates["/workspaces/w/catalogs/w/schemas/s/volumes"]; n != 1 {
		t.Errorf("volume created %d times", n)
	}
}

// TF4-1 (client half): a stale If-Match is a typed 412.
func TestIfMatch(t *testing.T) {
	srv := fake.New()
	defer srv.Close()
	c := newClient(t, srv)
	ctx := context.Background()
	if _, _, err := c.CreateWorkspace(ctx, client.WorkspaceCreate{Slug: "w", DisplayName: "W", ViewerGroups: []string{}}); err != nil {
		t.Fatal(err)
	}
	_, r, err := c.GetWorkspace(ctx, "w")
	if err != nil || r.ETag == "" {
		t.Fatalf("want ETag, got %v %v", r, err)
	}
	srv.Mutate("/workspaces/w", func(o map[string]any) { o["display_name"] = "changed in the UI" })
	other := "other"
	_, _, err = c.UpdateWorkspace(ctx, "w", client.WorkspaceUpdate{DefaultCatalog: &other}, r.ETag)
	if !client.IsPreconditionFailed(err) {
		t.Fatalf("want 412, got %v", err)
	}
	var apiErr *client.APIError
	if !errors.As(err, &apiErr) || apiErr.Code != "precondition_failed" {
		t.Errorf("want ErrorInfo code, got %#v", err)
	}
}

func TestPaging(t *testing.T) {
	srv := fake.New()
	defer srv.Close()
	c := newClient(t, srv)
	ctx := context.Background()
	for _, s := range []string{"a", "b", "c", "d", "e"} {
		if _, _, err := c.CreateWorkspace(ctx, client.WorkspaceCreate{Slug: s, DisplayName: s, ViewerGroups: []string{}}); err != nil {
			t.Fatal(err)
		}
	}
	all, err := c.ListWorkspaces(ctx, "")
	if err != nil || len(all) != 5 {
		t.Fatalf("want 5 across pages, got %d %v", len(all), err)
	}
}

func TestPathEscaping(t *testing.T) {
	if got := client.P("workspaces", "a/b", "x y"); got != "/workspaces/a%2Fb/x%20y" {
		t.Errorf("P = %s", got)
	}
}

// The principal PUT is a create without an Idempotency-Key: a lost answer is
// not retried (a retry would be refused 409, or create twice).
func TestPrincipalCreateNotRetried(t *testing.T) {
	srv := fake.New()
	defer srv.Close()
	c := newClient(t, srv)
	ctx := context.Background()
	if _, _, err := c.CreateWorkspace(ctx, client.WorkspaceCreate{Slug: "w", DisplayName: "W", ViewerGroups: []string{"g"}}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.CreateProject(ctx, "w", client.ProjectCreate{Slug: "p"}); err != nil {
		t.Fatal(err)
	}
	srv.FailAfterCommitOnce = true
	_, _, err := c.CreatePrincipal(ctx, "w", "p", []string{"g"})
	var apiErr *client.APIError
	if !errors.As(err, &apiErr) || apiErr.Status != 503 {
		t.Fatalf("want the 503 itself, got %v", err)
	}
	puts := 0
	for _, r := range srv.Requests {
		if r == "PUT "+client.BasePath+"/workspaces/w/projects/p/principal" {
			puts++
		}
	}
	if puts != 1 || srv.Creates["/workspaces/w/projects/p/principal"] != 1 {
		t.Errorf("PUT sent %d times, created %d times; want 1 and 1", puts, srv.Creates["/workspaces/w/projects/p/principal"])
	}
}
