package client

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// MinServiceVersions is the oldest x-service-version of each v1 service whose
// operations this provider calls (TF-1). The values are those of the
// openapi-v1.json contract the provider was built against; a service that
// reports an older version, or none, is refused at configure time.
var MinServiceVersions = map[string]string{
	"system":     "1.4",  // GET /config
	"catalog":    "1.14", // workspaces, catalogs, bindings, schemas, volumes; external volumes (1.13), storage location grants (1.14)
	"governance": "1.11", // permissions (grant)
	"projects":   "1.6",  // projects
	"jobs":       "1.5",  // jobs
}

// CompareVersions compares dotted numeric versions ("1.11" > "1.6").
// It returns -1, 0 or 1, or an error when either is not numeric.
func CompareVersions(a, b string) (int, error) {
	pa, err := parseVersion(a)
	if err != nil {
		return 0, err
	}
	pb, err := parseVersion(b)
	if err != nil {
		return 0, err
	}
	for i := 0; i < len(pa) || i < len(pb); i++ {
		var x, y int
		if i < len(pa) {
			x = pa[i]
		}
		if i < len(pb) {
			y = pb[i]
		}
		switch {
		case x < y:
			return -1, nil
		case x > y:
			return 1, nil
		}
	}
	return 0, nil
}

func parseVersion(v string) ([]int, error) {
	if v == "" {
		return nil, fmt.Errorf("empty version")
	}
	parts := strings.Split(v, ".")
	out := make([]int, len(parts))
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return nil, fmt.Errorf("version %q is not numeric", v)
		}
		out[i] = n
	}
	return out, nil
}

// CheckServiceVersions refuses a service whose reported versions are older
// than required. Every problem is listed in one error so an operator sees
// the whole gap at once.
func CheckServiceVersions(reported, required map[string]string) error {
	names := make([]string, 0, len(required))
	for n := range required {
		names = append(names, n)
	}
	sort.Strings(names)

	var problems []string
	for _, name := range names {
		need := required[name]
		have, ok := reported[name]
		if !ok {
			problems = append(problems, fmt.Sprintf("%s: not reported (need >= %s)", name, need))
			continue
		}
		cmp, err := CompareVersions(have, need)
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s: %v", name, err))
			continue
		}
		if cmp < 0 {
			problems = append(problems, fmt.Sprintf("%s: service has %s, provider needs >= %s", name, have, need))
		}
	}
	if len(problems) > 0 {
		return fmt.Errorf("the data service is older than this provider needs: %s", strings.Join(problems, "; "))
	}
	return nil
}
