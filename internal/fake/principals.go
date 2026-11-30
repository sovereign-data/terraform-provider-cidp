package fake

import (
	"net/http"
	"slices"
	"sort"
	"strings"
)

// A project's service principal (portal_data/job_principals.py), stored at
// /workspaces/{ws}/projects/{p}/principal without the fields the GET adds.

// NeedsPrincipal is the disabled_reason of a service-principal job held
// until its project has a principal.
const NeedsPrincipal = "needs_principal"

// principalView is the GET's answer (PrincipalOut), which the ETag covers:
// last_used_at and allowed_groups included.
func (s *Server) principalView(ws, project string) map[string]any {
	v := map[string]any{"exists": false, "client_id": nil, "username": nil, "groups": []any{}, "created_by": nil,
		"created_at": nil, "last_used_at": nil, "cannot_run": nil, "available": true,
		"allowed_groups": s.allowedGroups(ws, project)}
	if o, ok := s.Objects[principalPath(ws, project)]; ok {
		for k, x := range o {
			v[k] = x
		}
		v["exists"] = true
	}
	return v
}

func principalPath(ws, project string) string {
	return "/workspaces/" + ws + "/projects/" + project + "/principal"
}

// allowedGroups: the workspace's viewer and admin groups and the project's
// owner group and grantees, never a person. The fake has no project
// permissions API: a test seeds the grantees in the project's "grantees".
func (s *Server) allowedGroups(ws, project string) []any {
	set := map[string]bool{}
	if w, ok := s.Objects["/workspaces/"+ws]; ok {
		if vg, ok := w["viewer_groups"].([]any); ok {
			for _, g := range vg {
				set[g.(string)] = true
			}
		}
		set[str(w, "admin_group")] = true
	}
	if p, ok := s.Objects["/workspaces/"+ws+"/projects/"+project]; ok {
		set[str(p, "owner_group")] = true
		if gs, ok := p["grantees"].([]any); ok {
			for _, g := range gs {
				set[g.(string)] = true
			}
		}
	}
	var out []string
	for g := range set {
		if g != "" && !strings.Contains(g, "@") {
			out = append(out, g)
		}
	}
	sort.Strings(out)
	res := []any{}
	for _, g := range out {
		res = append(res, g)
	}
	return res
}

// principalChanged flips the project's service-principal jobs, as
// jobs.principal_changed: on create the held ones are enabled, on delete the
// enabled ones are held. It returns how many changed.
func (s *Server) principalChanged(ws, project string, present bool) int {
	prefix := "/workspaces/" + ws + "/projects/" + project + "/jobs/"
	n := 0
	for k, j := range s.Objects {
		if !strings.HasPrefix(k, prefix) || str(j, "run_as") != "service_principal" || j["deployed"] != true {
			continue
		}
		if present && str(j, "disabled_reason") == NeedsPrincipal {
			j["enabled"], j["disabled_reason"] = true, nil
			n++
		} else if !present && j["enabled"] == true {
			j["enabled"], j["disabled_reason"] = false, NeedsPrincipal
			n++
		}
	}
	return n
}

func (s *Server) principalOps(w http.ResponseWriter, r *http.Request, ws, project string, body map[string]any) {
	if _, ok := s.Objects["/workspaces/"+ws+"/projects/"+project]; !ok {
		writeErr(w, 404, "not_found", "No project "+project, nil)
		return
	}
	path := principalPath(ws, project)
	if r.Method != http.MethodGet {
		// If-Match is compared with the GET's answer, as preconditions.py does.
		if im := r.Header.Get("If-Match"); im != "" {
			if f := s.EditBeforeNextIfMatch; f != nil {
				s.EditBeforeNextIfMatch = nil
				if o, ok := s.Objects[path]; ok {
					f(o)
				}
			}
			if cur := ETagOf(s.principalView(ws, project)); s.FailNextIfMatch || im != cur {
				s.FailNextIfMatch = false
				writeErr(w, 412, "precondition_failed", "the object changed", map[string]any{"current_etag": cur})
				return
			}
		}
	}
	_, exists := s.Objects[path]
	switch r.Method {
	case http.MethodGet:
	case http.MethodPut:
		if exists {
			writeErr(w, 409, "conflict", "This project has a service principal", nil)
			return
		}
		raw, _ := body["groups"].([]any)
		var groups []string
		for _, g := range raw {
			if gs, ok := g.(string); ok && !slices.Contains(groups, gs) {
				groups = append(groups, gs)
			}
		}
		sort.Strings(groups)
		if len(groups) == 0 || len(groups) > 20 {
			writeErr(w, 422, "invalid_parameter", "Choose 1 to 20 groups for the service principal", nil)
			return
		}
		allowed := s.allowedGroups(ws, project)
		var outside []string
		for _, g := range groups {
			if !slices.Contains(allowed, any(g)) {
				outside = append(outside, g)
			}
		}
		if len(outside) > 0 {
			writeErr(w, 422, "invalid_parameter", "Not a group of this workspace or project: "+strings.Join(outside, ", "), nil)
			return
		}
		gs := []any{}
		for _, g := range groups {
			gs = append(gs, g)
		}
		if s.CanRunGroups != nil && !slices.ContainsFunc(groups, func(g string) bool { return slices.Contains(s.CanRunGroups, g) }) {
			writeErr(w, 409, "principal_cannot_run", "The service principal could not run this project's jobs: "+
				"its groups hold no CAN RUN on project "+project+". Choose a group that holds CAN RUN on the project", nil)
			return
		}
		cid := "portal-data-sp-" + ws + "-" + project
		s.Objects[path] = map[string]any{"client_id": cid, "username": "service-account-" + cid, "groups": gs,
			"created_by": ClientID, "created_at": "2026-11-16T00:00:00Z"}
		s.Creates[path]++
		s.principalChanged(ws, project, true)
	case http.MethodDelete:
		if !exists {
			writeErr(w, 404, "not_found", "This project has no service principal", nil)
			return
		}
		delete(s.Objects, path)
		writeJSON(w, 200, map[string]any{"stopped": s.principalChanged(ws, project, false)})
		return
	default:
		writeErr(w, 405, "method_not_allowed", r.Method, nil)
		return
	}
	v := s.principalView(ws, project)
	w.Header().Set("ETag", ETagOf(v))
	writeJSON(w, 200, v)
}

// UsePrincipal records a run of the project's principal (its last_used_at
// moves, and with it the ETag).
func (s *Server) UsePrincipal(ws, project, at string) {
	s.Mu.Lock()
	defer s.Mu.Unlock()
	if o, ok := s.Objects[principalPath(ws, project)]; ok {
		o["last_used_at"] = at
	}
}
