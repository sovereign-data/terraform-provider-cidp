package fake

import (
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// Storage locations (catalog service): registered S3 prefixes that catalogs,
// schemas and external volumes sit under, with CREATE EXTERNAL VOLUME grants.

const locations = "/storage-locations"

// CreateExternalVolume is the only privilege on a storage location.
const CreateExternalVolume = "CREATE EXTERNAL VOLUME"

var (
	locationName = regexp.MustCompile(`^[a-z][a-z0-9_]{1,39}$`)
	locationURL  = regexp.MustCompile(`^s3://([a-z0-9][a-z0-9.-]{1,61}[a-z0-9])((?:/[A-Za-z0-9_.-]+)*)$`)
	pathSegment  = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
)

func locationPath(name string) string { return locations + "/" + name }

// overlapping names the other location (or, with volumes, the external
// volume) whose URL is url, or lies above or below it; "" when none does. An
// external volume lies below its own location by design, so volumes are
// checked only against each other.
func (s *Server) overlapping(url string, volumes bool) string {
	for k, o := range s.Objects {
		var u string
		switch {
		case !volumes && strings.HasPrefix(k, locations+"/") && !strings.Contains(strings.TrimPrefix(k, locations+"/"), "/"):
			u = str(o, "url")
		case volumes && str(o, "volume_type") == "EXTERNAL":
			if loc, ok := s.Objects[locationPath(str(o, "storage_location"))]; ok {
				u = str(loc, "url") + "/" + str(o, "storage_path")
			}
		}
		if u == "" {
			continue
		}
		if u == url || strings.HasPrefix(url, u+"/") || strings.HasPrefix(u, url+"/") {
			return k
		}
	}
	return ""
}

// inUse: what sits under the location (catalogs, schemas, external volumes).
func (s *Server) inUse(name string) (catalogs, schemas, volumes int) {
	for k, o := range s.Objects {
		switch {
		case strings.HasPrefix(k, "/catalogs/") && strings.Count(k, "/") == 2 && str(o, "storage_location") == name:
			catalogs++
		case strings.Contains(k, "/schemas/") && strings.Count(k, "/") == 6 && str(o, "location_name") == name:
			schemas++
		case str(o, "volume_type") == "EXTERNAL" && str(o, "storage_location") == name:
			volumes++
		}
	}
	return
}

func (s *Server) locationView(o map[string]any) map[string]any {
	v := clone(o)
	v["catalogs"], v["schemas"], _ = s.inUse(str(o, "name"))
	return v
}

func (s *Server) listLocations(w http.ResponseWriter, r *http.Request) {
	var names []string
	for k := range s.Objects {
		if rest, ok := strings.CutPrefix(k, locations+"/"); ok && !strings.Contains(rest, "/") {
			names = append(names, rest)
		}
	}
	sort.Strings(names)
	start := 0
	if c := r.URL.Query().Get("cursor"); c != "" {
		_, _ = fmt.Sscanf(c, "%d", &start)
	}
	end := min(start+2, len(names)) // pages of 2, as list()
	items := []any{}
	for _, n := range names[start:end] {
		items = append(items, s.locationView(s.Objects[locationPath(n)]))
	}
	var next any
	if end < len(names) {
		next = fmt.Sprintf("%d", end)
	}
	writeJSON(w, 200, map[string]any{"items": items, "next_cursor": next})
}

func (s *Server) createLocation(w http.ResponseWriter, body map[string]any) {
	name, url := str(body, "name"), str(body, "url")
	if !locationName.MatchString(name) {
		writeErr(w, 422, "invalid_parameter", "name: 2 to 40 lowercase letters, digits or '_', starting with a letter", nil)
		return
	}
	if !locationURL.MatchString(url) || len(url) > 500 {
		writeErr(w, 422, "invalid_parameter", "url: s3://bucket[/prefix], no trailing '/'", nil)
		return
	}
	if _, ok := s.Objects[locationPath(name)]; ok {
		writeErr(w, 409, "taken", "A storage location "+name+" exists", nil)
		return
	}
	if k := s.overlapping(url, false); k != "" {
		writeErr(w, 409, "location_overlap", "The URL overlaps "+k, nil)
		return
	}
	var comment any
	if c := str(body, "comment"); c != "" {
		comment = c
	}
	o := map[string]any{"name": name, "url": url, "comment": comment}
	s.Objects[locationPath(name)] = o
	s.Creates[locations]++
	writeJSON(w, 201, s.locationView(o))
}

func (s *Server) locationOps(w http.ResponseWriter, r *http.Request, name string, body map[string]any) {
	if r.Header.Get("If-Match") != "" {
		writeErr(w, 400, "invalid_parameter", "If-Match on a path with no GET", nil)
		return
	}
	o, ok := s.Objects[locationPath(name)]
	if !ok {
		writeErr(w, 404, "not_found", "No storage location "+name, nil)
		return
	}
	switch r.Method {
	case http.MethodPatch:
		o["comment"] = nil
		if c := str(body, "comment"); c != "" {
			o["comment"] = c
		}
		writeJSON(w, 200, s.locationView(o))
	case http.MethodDelete:
		if c, sc, v := s.inUse(name); c+sc+v > 0 {
			writeErr(w, 409, "location_in_use",
				fmt.Sprintf("%d catalogs, %d schemas and %d external volumes sit under %s", c, sc, v, name), nil)
			return
		}
		s.deleteTree(locationPath(name)) // its grants go with it
		w.WriteHeader(204)
	default:
		writeErr(w, 405, "method_not_allowed", r.Method, nil)
	}
}

// LocationGrants returns group → privileges on a location (test checks).
func (s *Server) LocationGrants(name string) map[string][]string {
	s.Mu.Lock()
	defer s.Mu.Unlock()
	out := map[string][]string{}
	if p, ok := s.Objects[locationPath(name)+"/permissions"]; ok {
		for _, g := range p["grants"].([]any) {
			gm := g.(map[string]any)
			out[str(gm, "group")] = append(out[str(gm, "group")], str(gm, "privilege"))
		}
	}
	return out
}

// SetLocationGrants replaces a location's grants (an edit in the portal).
func (s *Server) SetLocationGrants(name string, grants map[string][]string) {
	s.Mu.Lock()
	defer s.Mu.Unlock()
	s.Objects[locationPath(name)+"/permissions"] = map[string]any{"grants": grantRows(grants)}
}

func grantRows(grants map[string][]string) []any {
	var groups []string
	for g := range grants {
		groups = append(groups, g)
	}
	sort.Strings(groups)
	rows := []any{}
	for _, g := range groups {
		for _, p := range grants[g] {
			rows = append(rows, map[string]any{"group": g, "privilege": p, "granted_by": ClientID,
				"granted_at": "2026-11-16T00:00:00Z"})
		}
	}
	return rows
}

func (s *Server) locationPermissions(w http.ResponseWriter, r *http.Request, name string, body map[string]any) {
	if _, ok := s.Objects[locationPath(name)]; !ok {
		writeErr(w, 404, "not_found", "No storage location "+name, nil)
		return
	}
	pp := locationPath(name) + "/permissions"
	obj, ok := s.Objects[pp]
	if !ok {
		obj = map[string]any{"grants": []any{}}
		s.Objects[pp] = obj
	}
	switch r.Method {
	case http.MethodGet:
	case http.MethodPut:
		if !s.checkIfMatch(w, r, obj) {
			return
		}
		in, _ := body["grants"].([]any)
		grants := map[string][]string{}
		for _, g := range in {
			gm, _ := g.(map[string]any)
			group, priv := strings.TrimSpace(str(gm, "group")), str(gm, "privilege")
			if priv != CreateExternalVolume {
				writeErr(w, 422, "invalid_parameter", fmt.Sprintf("Unknown privilege %q", priv), nil)
				return
			}
			if strings.Contains(group, "@") {
				writeErr(w, 422, "person", "Grants on a storage location are to groups", nil)
				return
			}
			if group == "" {
				writeErr(w, 422, "invalid_parameter", "group is empty", nil)
				return
			}
			if !slices.Contains(grants[group], priv) {
				grants[group] = append(grants[group], priv)
			}
		}
		obj["grants"] = grantRows(grants)
	default:
		writeErr(w, 405, "method_not_allowed", r.Method, nil)
		return
	}
	w.Header().Set("ETag", ETagOf(obj))
	writeJSON(w, 200, obj)
}

// externalVolume checks an EXTERNAL volume's location and path as the
// service does, and returns them as stored (the path without outer '/').
func (s *Server) externalVolume(w http.ResponseWriter, location, path string) (string, string, bool) {
	// FA8: checked before the location is looked up, so an unknown location
	// is refused alike.
	if s.CallerGroups != nil && !s.mayCreateExternal(location) {
		writeErr(w, 403, "forbidden", "Creating an external volume needs data.admin, or CREATE EXTERNAL VOLUME on "+
			"the storage location", map[string]any{"privilege": CreateExternalVolume})
		return "", "", false
	}
	loc, ok := s.Objects[locationPath(location)]
	if location == "" || !ok {
		writeErr(w, 422, "storage_location", "No such storage location", nil)
		return "", "", false
	}
	p := strings.Trim(path, "/")
	valid := p != "" && len(p) <= 500
	for _, sg := range strings.Split(p, "/") {
		if !pathSegment.MatchString(sg) || sg == "." || sg == ".." {
			valid = false
		}
	}
	if !valid {
		writeErr(w, 422, "storage_path", "The path is folders of letters, digits, '_', '-' and '.' below the "+
			"storage location, none of them '.' or '..'", nil)
		return "", "", false
	}
	if k := s.overlapping(str(loc, "url")+"/"+p, true); k != "" {
		writeErr(w, 409, "location_overlap", "The path overlaps "+k, nil)
		return "", "", false
	}
	return location, p, true
}

// mayCreateExternal: one of the caller's groups holds CREATE EXTERNAL VOLUME
// on the location.
func (s *Server) mayCreateExternal(location string) bool {
	p, ok := s.Objects[locationPath(location)+"/permissions"]
	if !ok {
		return false
	}
	for _, g := range p["grants"].([]any) {
		gm := g.(map[string]any)
		if str(gm, "privilege") == CreateExternalVolume && slices.Contains(s.CallerGroups, str(gm, "group")) {
			return true
		}
	}
	return false
}
