// Package fake is an in-memory stand-in for the CIDP data API v1, used by
// the unit and plugin tests. It implements what the provider relies on:
// GET /config, OIDC discovery and the client-credentials grant, strong ETags
// with If-Match (412 on mismatch), Idempotency-Key replay, cursor paging, and
// the destroy refusals of schemas (tables), catalogs and volumes (confirm),
// storage locations with their grants, and external volumes.
package fake

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"sort"
	"strings"
	"sync"
)

const (
	ClientID     = "tf-test"
	ClientSecret = "tf-test-secret"
	Token        = "fake-access-token"
)

// Server is the fake. Fields can be changed by tests between steps (lock Mu).
type Server struct {
	*httptest.Server

	Mu              sync.Mutex
	ServiceVersions map[string]string
	Objects         map[string]map[string]any // object path → JSON object
	Tables          map[string]int            // schema path → table count
	VolumeFiles     map[string]int            // volume path → file count
	Creates         map[string]int            // collection path → successful creates
	Requests        []string                  // "METHOD path" log

	// FailAfterCommitOnce: the next keyed POST (or principal PUT, a create
	// without a key) is applied, then answered 503, as if the connection
	// dropped after the service committed.
	FailAfterCommitOnce bool
	// FailNextIfMatch: the next request carrying If-Match gets 412.
	FailNextIfMatch bool
	// EditBeforeNextIfMatch: called once on the object the next If-Match
	// request targets, before the tag is compared: a concurrent edit that
	// lands between Terraform's plan and its apply.
	EditBeforeNextIfMatch func(obj map[string]any)
	// CallerGroups: when set, the caller lacks data.admin and is a workspace
	// administrator in these groups. Then an external volume needs one of
	// them to hold CREATE EXTERNAL VOLUME on its storage location (FA8).
	// Nil: the caller has data.admin, as the Terraform principal usually does.
	CallerGroups []string
	// CanRunGroups: when set, the groups that hold CAN RUN on every project.
	// A service principal with none of them is refused with 409
	// principal_cannot_run (#941). Nil: every group may run.
	CanRunGroups []string

	idem map[string]idemEntry
}

type idemEntry struct {
	fingerprint string
	status      int
	body        []byte
}

// New starts a fake with the service versions of the contract the provider
// was built against.
func New() *Server {
	s := &Server{
		ServiceVersions: map[string]string{
			"system": "1.6", "catalog": "1.15", "governance": "1.28", "projects": "1.9", "jobs": "1.11",
		},
		Objects:     map[string]map[string]any{},
		Tables:      map[string]int{},
		VolumeFiles: map[string]int{},
		Creates:     map[string]int{},
		idem:        map[string]idemEntry{},
	}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	return s
}

// ETagOf is the service's strong tag: sha256 of the canonical JSON, 24 hex.
func ETagOf(obj map[string]any) string {
	b, _ := json.Marshal(obj) // map keys are sorted: canonical enough
	sum := sha256.Sum256(b)
	return `"` + hex.EncodeToString(sum[:])[:24] + `"`
}

// Put stores an object directly (test setup), path relative to /api/data/v1.
func (s *Server) Put(path string, obj map[string]any) {
	s.Mu.Lock()
	defer s.Mu.Unlock()
	s.Objects[path] = obj
}

// Get returns a copy of a stored object.
func (s *Server) Get(path string) map[string]any {
	s.Mu.Lock()
	defer s.Mu.Unlock()
	o, ok := s.Objects[path]
	if !ok {
		return nil
	}
	return clone(o)
}

// Mutate changes a stored object in place (an edit "in the UI").
func (s *Server) Mutate(path string, f func(map[string]any)) {
	s.Mu.Lock()
	defer s.Mu.Unlock()
	if o, ok := s.Objects[path]; ok {
		f(o)
	}
}

func clone(o map[string]any) map[string]any {
	b, _ := json.Marshal(o)
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	return out
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, code, msg string, details map[string]any) {
	writeJSON(w, status, map[string]any{"code": code, "message": msg, "details": details, "request_id": "fake"})
}

const base = "/api/data/v1"

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	s.Mu.Lock()
	defer s.Mu.Unlock()
	s.Requests = append(s.Requests, r.Method+" "+r.URL.EscapedPath())

	switch r.URL.Path {
	case "/realms/test/.well-known/openid-configuration":
		writeJSON(w, 200, map[string]any{"token_endpoint": s.URL + "/realms/test/protocol/openid-connect/token"})
		return
	case "/realms/test/protocol/openid-connect/token":
		_ = r.ParseForm()
		if r.PostForm.Get("grant_type") != "client_credentials" ||
			r.PostForm.Get("client_id") != ClientID || r.PostForm.Get("client_secret") != ClientSecret {
			writeJSON(w, 401, map[string]any{"error": "unauthorized_client", "error_description": "bad client credentials"})
			return
		}
		writeJSON(w, 200, map[string]any{"access_token": Token, "expires_in": 300, "token_type": "Bearer"})
		return
	case base + "/config":
		writeJSON(w, 200, map[string]any{
			"api_version": "v1", "service_version": "test", "issuer": s.URL + "/realms/test",
			"client_id": "portal", "audience": "portal-data", "polaris_uri": nil, "polaris_realm": "x",
			"object_store_uri": nil, "object_store_path_style": true, "capabilities": []string{},
			"service_versions": s.ServiceVersions,
		})
		return
	}
	if !strings.HasPrefix(r.URL.Path, base+"/") {
		writeErr(w, 404, "not_found", "no route", nil)
		return
	}
	if r.Header.Get("Authorization") != "Bearer "+Token {
		writeErr(w, 401, "unauthenticated", "missing or bad token", nil)
		return
	}

	raw, _ := io.ReadAll(r.Body)
	path := strings.TrimPrefix(r.URL.EscapedPath(), base)

	// Idempotency-Key replay (keyed POSTs).
	key := r.Header.Get("Idempotency-Key")
	fp := r.Method + " " + path + " " + string(raw)
	if key != "" {
		if e, ok := s.idem[key]; ok {
			if e.fingerprint != fp {
				writeErr(w, 409, "idempotency_conflict", "key reused with another body", nil)
				return
			}
			w.Header().Set("Idempotent-Replayed", "true")
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(e.status)
			_, _ = w.Write(e.body)
			return
		}
	}

	rec := httptest.NewRecorder()
	s.route(rec, r, path, raw)

	principalPut := r.Method == http.MethodPut && strings.HasSuffix(path, "/principal")
	if (key != "" || principalPut) && rec.Code >= 200 && rec.Code < 300 {
		if key != "" {
			s.idem[key] = idemEntry{fingerprint: fp, status: rec.Code, body: rec.Body.Bytes()}
		}
		if s.FailAfterCommitOnce {
			s.FailAfterCommitOnce = false
			writeErr(w, 503, "unavailable", "connection dropped after commit", nil)
			return
		}
	}
	for k, v := range rec.Header() {
		w.Header()[k] = v
	}
	w.WriteHeader(rec.Code)
	_, _ = w.Write(rec.Body.Bytes())
}

// checkIfMatch answers 412 (and returns false) when If-Match is stale.
func (s *Server) checkIfMatch(w http.ResponseWriter, r *http.Request, obj map[string]any) bool {
	im := r.Header.Get("If-Match")
	if im == "" {
		return true
	}
	if f := s.EditBeforeNextIfMatch; f != nil {
		s.EditBeforeNextIfMatch = nil
		f(obj)
	}
	cur := ETagOf(obj)
	if s.FailNextIfMatch || im != cur {
		s.FailNextIfMatch = false
		writeErr(w, 412, "precondition_failed", "the object changed", map[string]any{"current_etag": cur})
		return false
	}
	return true
}

func (s *Server) getOne(w http.ResponseWriter, path string) {
	obj, ok := s.Objects[path]
	if !ok {
		writeErr(w, 404, "not_found", path+" not found", nil)
		return
	}
	w.Header().Set("ETag", ETagOf(obj))
	writeJSON(w, 200, obj)
}

func (s *Server) list(w http.ResponseWriter, r *http.Request, collection string) {
	prefix := collection + "/"
	var keys []string
	for k := range s.Objects {
		if strings.HasPrefix(k, prefix) && !strings.Contains(strings.TrimPrefix(k, prefix), "/") {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	// Pages of 2 so tests exercise next_cursor.
	start := 0
	if c := r.URL.Query().Get("cursor"); c != "" {
		_, _ = fmt.Sscanf(c, "%d", &start)
	}
	end := start + 2
	if end > len(keys) {
		end = len(keys)
	}
	items := []any{}
	for _, k := range keys[start:end] {
		items = append(items, s.Objects[k])
	}
	var next any
	if end < len(keys) {
		next = fmt.Sprintf("%d", end)
	}
	writeJSON(w, 200, map[string]any{"items": items, "next_cursor": next})
}

func (s *Server) create(w http.ResponseWriter, collection, id string, obj map[string]any) {
	p := collection + "/" + url.PathEscape(id)
	if _, exists := s.Objects[p]; exists {
		writeErr(w, 409, "already_exists", id+" already exists", nil)
		return
	}
	s.Objects[p] = obj
	s.Creates[collection]++
	w.Header().Set("ETag", ETagOf(obj))
	writeJSON(w, 201, obj)
}

func (s *Server) deleteTree(path string) {
	for k := range s.Objects {
		if k == path || strings.HasPrefix(k, path+"/") {
			delete(s.Objects, k)
		}
	}
}

func str(m map[string]any, k string) string {
	v, _ := m[k].(string)
	return v
}

func orDefault(v any, d any) any {
	if v == nil {
		return d
	}
	return v
}

func (s *Server) route(w http.ResponseWriter, r *http.Request, path string, raw []byte) {
	var body map[string]any
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &body); err != nil {
			writeErr(w, 422, "invalid_parameter", "bad json", nil)
			return
		}
	}
	segs := strings.Split(strings.TrimPrefix(path, "/"), "/")
	seg := func(i int) string {
		v, _ := url.PathUnescape(segs[i])
		return v
	}
	n := len(segs)

	switch {
	// /workspaces
	case n == 1 && segs[0] == "workspaces":
		if r.Method == http.MethodGet {
			s.list(w, r, "/workspaces")
			return
		}
		slug := str(body, "slug")
		ws := map[string]any{
			"slug": slug, "display_name": body["display_name"], "home_catalog": slug,
			"default_schema": "default", "status": "active", "viewer_groups": body["viewer_groups"],
			"admin_group": body["admin_group"], "allowed_actions": []any{}, "external_id": body["external_id"],
			"default_catalog": slug,
		}
		s.create(w, "/workspaces", slug, ws)
		if _, ok := s.Objects["/catalogs/"+slug]; !ok {
			s.Objects["/catalogs/"+slug] = map[string]any{
				"name": slug, "isolation": "isolated", "comment": nil, "owner_group": body["admin_group"],
				"home_workspace": slug, "location": nil, "storage_location": nil,
				"bindings": []any{map[string]any{"workspace": slug, "binding": "read_write"}},
			}
		}
	case n == 2 && segs[0] == "workspaces":
		s.objectOps(w, r, path, body, func(o map[string]any) { o["default_catalog"] = body["default_catalog"] })

	// /catalogs
	case n == 1 && segs[0] == "catalogs":
		if r.Method == http.MethodGet {
			s.list(w, r, "/catalogs")
			return
		}
		name := str(body, "name")
		s.create(w, "/catalogs", name, map[string]any{
			"name": name, "isolation": orDefault(body["isolation"], "open"), "comment": body["comment"],
			"owner_group": body["owner_group"], "home_workspace": nil, "location": nil,
			"storage_location": body["storage_location"], "bindings": []any{},
		})
	case n == 2 && segs[0] == "catalogs":
		if r.Method == http.MethodDelete {
			// Mirrors the service: only a catalog with no schemas left.
			for k := range s.Objects {
				if strings.Contains(k, "/catalogs/"+segs[1]+"/schemas/") {
					writeErr(w, 409, "catalog_not_empty", "the catalog still holds schemas", nil)
					return
				}
			}
		}
		s.objectOps(w, r, path, body, func(o map[string]any) {
			if v, ok := body["isolation"]; ok && v != nil {
				o["isolation"] = v
			}
			if v, ok := body["comment"]; ok {
				o["comment"] = v
			}
		})
	case n == 3 && segs[0] == "catalogs" && segs[2] == "bindings":
		cat, ok := s.Objects["/catalogs/"+segs[1]]
		if !ok {
			writeErr(w, 404, "not_found", "no catalog", nil)
			return
		}
		writeJSON(w, 200, map[string]any{"items": cat["bindings"], "next_cursor": nil})
	case n == 4 && segs[0] == "catalogs" && segs[2] == "bindings":
		if r.Header.Get("If-Match") != "" {
			writeErr(w, 400, "invalid_parameter", "If-Match on a path with no GET", nil)
			return
		}
		cat, ok := s.Objects["/catalogs/"+segs[1]]
		if !ok {
			writeErr(w, 404, "not_found", "no catalog", nil)
			return
		}
		wsName := seg(3)
		var kept []any
		found := false
		for _, b := range cat["bindings"].([]any) {
			bm := b.(map[string]any)
			if bm["workspace"] == wsName {
				found = true
				continue
			}
			kept = append(kept, bm)
		}
		switch r.Method {
		case http.MethodPut:
			nb := map[string]any{"workspace": wsName, "binding": body["binding"]}
			cat["bindings"] = append(kept, nb)
			writeJSON(w, 200, nb)
		case http.MethodDelete:
			if !found {
				writeErr(w, 404, "not_found", "no binding", nil)
				return
			}
			if kept == nil {
				kept = []any{}
			}
			cat["bindings"] = kept
			w.WriteHeader(204)
		}

	// /storage-locations[/{name}[/permissions]]: no single-object GET, so
	// the location itself has no ETag and its PATCH and DELETE take no If-Match.
	case n == 1 && segs[0] == "storage-locations":
		if r.Method == http.MethodGet {
			s.listLocations(w, r)
			return
		}
		s.createLocation(w, body)
	case n == 2 && segs[0] == "storage-locations":
		s.locationOps(w, r, seg(1), body)
	case n == 3 && segs[0] == "storage-locations" && segs[2] == "permissions":
		s.locationPermissions(w, r, seg(1), body)

	// schemas: /workspaces/{ws}/catalogs/{c}/schemas[/{s}]
	case n == 5 && segs[2] == "catalogs" && segs[4] == "schemas":
		if r.Method == http.MethodGet {
			s.list(w, r, path)
			return
		}
		name := str(body, "name")
		s.create(w, path, name, map[string]any{
			"name": name, "catalog_name": seg(3), "full_name": seg(3) + "." + name,
			"location_name": body["location_name"], "storage_root": nil,
		})
	case n == 6 && segs[2] == "catalogs" && segs[4] == "schemas":
		if r.Method == http.MethodDelete {
			obj, ok := s.Objects[path]
			if ok && s.Tables[path] > 0 && r.URL.Query().Get("confirm") != seg(5) {
				writeErr(w, 409, "schema_not_empty",
					fmt.Sprintf("schema %s holds %d tables; pass confirm=%s to drop it with them", str(obj, "full_name"), s.Tables[path], seg(5)), nil)
				return
			}
		}
		s.objectOps(w, r, path, body, nil)

	// volumes: .../schemas/{s}/volumes[/{v}[/files]]
	case n == 7 && segs[6] == "volumes":
		if r.Method == http.MethodGet {
			s.list(w, r, path)
			return
		}
		name := str(body, "name")
		vtype := orDefault(body["volume_type"], "MANAGED")
		var location, storagePath any
		if vtype == "EXTERNAL" {
			loc, p, ok := s.externalVolume(w, str(body, "storage_location"), str(body, "storage_path"))
			if !ok {
				return
			}
			location, storagePath = loc, p
		} else if body["storage_location"] != nil || body["storage_path"] != nil {
			writeErr(w, 422, "volume_type", "A storage location is for an EXTERNAL volume", nil)
			return
		}
		s.create(w, path, name, map[string]any{
			"volume_id": "vol-" + name, "name": name, "catalog_name": seg(3), "schema_name": seg(5),
			"full_name": seg(3) + "." + seg(5) + "." + name, "volume_type": vtype, "comment": body["comment"],
			"owner_group": body["owner_group"], "privileges": []any{}, "read_only": false,
			"storage_location": location, "storage_path": storagePath,
			"created_at": "2026-11-16T00:00:00Z", "created_by": ClientID,
		})
	case n == 8 && segs[6] == "volumes":
		if r.Method == http.MethodDelete && r.URL.Query().Get("confirm") != seg(7) {
			writeErr(w, 400, "invalid_parameter", "confirm must repeat the volume name", nil)
			return
		}
		// An external volume's files are the producer's: they stay behind
		// (VolumeFiles is left as is); a managed volume's go with it.
		if r.Method == http.MethodDelete && str(s.Objects[path], "volume_type") != "EXTERNAL" {
			defer func() {
				if _, ok := s.Objects[path]; !ok {
					delete(s.VolumeFiles, path)
				}
			}()
		}
		s.objectOps(w, r, path, body, nil)
	case n == 9 && segs[6] == "volumes" && segs[8] == "files":
		vp := strings.TrimSuffix(path, "/files")
		if _, ok := s.Objects[vp]; !ok {
			writeErr(w, 404, "not_found", "no volume", nil)
			return
		}
		items := []any{}
		for i := 0; i < s.VolumeFiles[vp]; i++ {
			items = append(items, map[string]any{"name": fmt.Sprintf("f%d", i), "path": fmt.Sprintf("f%d", i), "kind": "file", "size_bytes": 1, "modified_at": nil})
		}
		writeJSON(w, 200, map[string]any{"items": items})

	// permissions: /workspaces/{ws}/permissions/{type}/{full_name}
	case n == 5 && segs[2] == "permissions":
		obj, ok := s.Objects[path]
		if !ok {
			obj = map[string]any{
				"securable_type": seg(3), "full_name": seg(4), "owner": nil, "owner_inherited_from": nil,
				"privilege_assignments": []any{}, "inherited_assignments": []any{},
				"valid_privileges": validPrivileges(seg(3)),
				"my_privileges":    []any{}, "can_manage": true,
			}
			s.Objects[path] = obj
		}
		if r.Method == http.MethodPatch {
			if !s.checkIfMatch(w, r, obj) {
				return
			}
			if bad := invalidPrivilege(seg(3), body); bad != "" {
				writeErr(w, 422, "invalid_parameter", bad, nil)
				return
			}
			applyPermChanges(obj, body)
		}
		w.Header().Set("ETag", ETagOf(obj))
		writeJSON(w, 200, obj)

	// projects: /workspaces/{ws}/projects[/{p}]
	case n == 3 && segs[2] == "projects":
		if r.Method == http.MethodGet {
			s.list(w, r, path)
			return
		}
		slug := str(body, "slug")
		s.create(w, path, slug, map[string]any{
			"id": "prj-" + slug, "slug": slug, "name": orDefault(body["name"], ""),
			"description": orDefault(body["description"], ""), "git_url": body["git_url"],
			"default_branch": orDefault(body["branch"], "main"), "owner_group": body["owner_group"],
			"privileges": []any{}, "personal": false, "created_at": "2026-11-16T00:00:00Z",
			"created_by": ClientID, "type": "blank", "template": body["template"], "job_count": 0, "branches": []any{},
		})
	case n == 4 && segs[2] == "projects":
		if r.Method == http.MethodDelete && r.URL.Query().Get("confirm") != seg(3) {
			writeErr(w, 400, "invalid_parameter", "confirm must repeat the slug", nil)
			return
		}
		s.objectOps(w, r, path, body, nil)

	// a project's service principal
	case n == 5 && segs[2] == "projects" && segs[4] == "principal":
		s.principalOps(w, r, seg(1), seg(3), body)

	// jobs: /workspaces/{ws}/projects/{p}/jobs[/{j}]
	case n == 5 && segs[4] == "jobs":
		s.list(w, r, path)
	case n == 6 && segs[4] == "jobs":
		if r.Method == http.MethodDelete {
			writeErr(w, 405, "method_not_allowed", "jobs are deployed, not deleted", nil)
			return
		}
		// Enabling a service-principal job is refused while the project has
		// no principal (routers/jobs.py enable_job).
		if j, ok := s.Objects[path]; ok && r.Method == http.MethodPatch && body["enabled"] == true &&
			str(j, "run_as") == "service_principal" && s.Objects[principalPath(seg(1), seg(3))] == nil {
			writeErr(w, 409, "conflict", seg(5)+" runs as the project's service principal, which does not exist", nil)
			return
		}
		s.objectOps(w, r, path, body, func(o map[string]any) {
			o["enabled"] = body["enabled"]
			if body["enabled"] == true {
				o["disabled_reason"] = nil
			}
		})

	default:
		writeErr(w, 404, "not_found", "no route for "+path, nil)
	}
}

// objectOps: GET / PATCH (via update) / DELETE of one stored object.
func (s *Server) objectOps(w http.ResponseWriter, r *http.Request, path string, body map[string]any, update func(map[string]any)) {
	obj, ok := s.Objects[path]
	if !ok {
		writeErr(w, 404, "not_found", path+" not found", nil)
		return
	}
	switch r.Method {
	case http.MethodGet:
		s.getOne(w, path)
	case http.MethodPatch:
		if update == nil {
			writeErr(w, 405, "method_not_allowed", "no PATCH", nil)
			return
		}
		if !s.checkIfMatch(w, r, obj) {
			return
		}
		update(obj)
		s.getOne(w, path)
	case http.MethodDelete:
		if !s.checkIfMatch(w, r, obj) {
			return
		}
		s.deleteTree(path)
		w.WriteHeader(204)
	default:
		writeErr(w, 405, "method_not_allowed", r.Method, nil)
	}
	_ = body
}

// Privileges per securable type, as the service spells them
// (portal_data/governance.py VALID): with spaces, not underscores.
var privilegesByType = map[string][]string{
	"catalog": {"USE CATALOG", "USE SCHEMA", "BROWSE", "READ METADATA", "SELECT", "MODIFY",
		"CREATE SCHEMA", "CREATE TABLE", "APPLY TAG", "MANAGE", "ALL PRIVILEGES", "READ PERSONAL"},
	"schema": {"USE SCHEMA", "READ METADATA", "SELECT", "MODIFY", "CREATE TABLE", "APPLY TAG", "MANAGE",
		"ALL PRIVILEGES", "READ PERSONAL"},
	"table": {"READ METADATA", "SELECT", "MODIFY", "APPLY TAG", "MANAGE", "ALL PRIVILEGES", "READ PERSONAL"},
}

func validPrivileges(securableType string) []any {
	out := []any{}
	for _, p := range privilegesByType[securableType] {
		out = append(out, p)
	}
	return out
}

// invalidPrivilege returns the service's 422 message for the first added
// privilege that is unknown or not valid on the securable type, or "".
func invalidPrivilege(securableType string, body map[string]any) string {
	changes, _ := body["changes"].([]any)
	for _, c := range changes {
		add, _ := c.(map[string]any)["add"].([]any)
		for _, v := range add {
			p, _ := v.(string)
			if !slices.Contains(privilegesByType["catalog"], p) {
				return fmt.Sprintf("Unknown privilege %q", p)
			}
			if !slices.Contains(privilegesByType[securableType], p) {
				return fmt.Sprintf("%s is not valid on a %s", p, securableType)
			}
		}
	}
	return ""
}

func applyPermChanges(obj map[string]any, body map[string]any) {
	assign := map[string]map[string]bool{}
	var order []string
	for _, a := range obj["privilege_assignments"].([]any) {
		am := a.(map[string]any)
		p := am["principal"].(string)
		if assign[p] == nil {
			assign[p] = map[string]bool{}
			order = append(order, p)
		}
		for _, v := range am["privileges"].([]any) {
			assign[p][v.(string)] = true
		}
	}
	changes, _ := body["changes"].([]any)
	for _, c := range changes {
		cm := c.(map[string]any)
		p := cm["principal"].(string)
		if assign[p] == nil {
			assign[p] = map[string]bool{}
			order = append(order, p)
		}
		if add, ok := cm["add"].([]any); ok {
			for _, v := range add {
				assign[p][v.(string)] = true
			}
		}
		if rm, ok := cm["remove"].([]any); ok {
			for _, v := range rm {
				delete(assign[p], v.(string))
			}
		}
	}
	out := []any{}
	for _, p := range order {
		if len(assign[p]) == 0 {
			continue
		}
		var privs []string
		for v := range assign[p] {
			privs = append(privs, v)
		}
		sort.Strings(privs)
		pa := make([]any, len(privs))
		for i, v := range privs {
			pa[i] = v
		}
		out = append(out, map[string]any{"principal": p, "privileges": pa, "inherited_from": nil})
	}
	obj["privilege_assignments"] = out
}
