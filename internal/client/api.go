package client

import (
	"context"
	"net/http"
	"net/url"
)

// The v1 shapes the provider uses, field names as in openapi-v1.json.
// Only stable operations appear here (TF-2).

// ---- workspaces (catalog service) ----

type WorkspaceCreate struct {
	Slug         string   `json:"slug"`
	DisplayName  string   `json:"display_name"`
	ViewerGroups []string `json:"viewer_groups"`
	AdminGroup   *string  `json:"admin_group,omitempty"`
	ExternalID   *string  `json:"external_id,omitempty"`
}

type WorkspaceInfo struct {
	Slug           string   `json:"slug"`
	DisplayName    string   `json:"display_name"`
	HomeCatalog    string   `json:"home_catalog"`
	DefaultSchema  string   `json:"default_schema"`
	Status         string   `json:"status"`
	ViewerGroups   []string `json:"viewer_groups"`
	AdminGroup     *string  `json:"admin_group"`
	ExternalID     *string  `json:"external_id"`
	DefaultCatalog *string  `json:"default_catalog"`
}

type WorkspaceUpdate struct {
	DefaultCatalog *string `json:"default_catalog"`
}

func (c *Client) CreateWorkspace(ctx context.Context, in WorkspaceCreate) (*WorkspaceInfo, *Response, error) {
	var out WorkspaceInfo
	r, err := c.Do(ctx, Request{Method: http.MethodPost, Path: "/workspaces", Body: in, Keyed: true}, &out)
	return &out, r, err
}

func (c *Client) GetWorkspace(ctx context.Context, slug string) (*WorkspaceInfo, *Response, error) {
	var out WorkspaceInfo
	r, err := c.Get(ctx, P("workspaces", slug), &out)
	return &out, r, err
}

func (c *Client) UpdateWorkspace(ctx context.Context, slug string, in WorkspaceUpdate, etag string) (*WorkspaceInfo, *Response, error) {
	var out WorkspaceInfo
	r, err := c.Do(ctx, Request{Method: http.MethodPatch, Path: P("workspaces", slug), Body: in, IfMatch: etag}, &out)
	return &out, r, err
}

func (c *Client) DeleteWorkspace(ctx context.Context, slug, etag string) error {
	_, err := c.Do(ctx, Request{Method: http.MethodDelete, Path: P("workspaces", slug), IfMatch: etag}, nil)
	return err
}

func (c *Client) ListWorkspaces(ctx context.Context, externalID string) ([]WorkspaceInfo, error) {
	q := url.Values{}
	if externalID != "" {
		q.Set("external_id", externalID)
	}
	return ListAll[WorkspaceInfo](ctx, c, "/workspaces", q)
}

// ---- catalogs ----

type CatalogBinding struct {
	Workspace string `json:"workspace"`
	Binding   string `json:"binding"`
}

type CatalogCreate struct {
	Name            string  `json:"name"`
	OwnerGroup      string  `json:"owner_group"`
	Comment         *string `json:"comment,omitempty"`
	StorageLocation *string `json:"storage_location,omitempty"`
	Isolation       string  `json:"isolation,omitempty"`
}

type CatalogInfo struct {
	Name            string           `json:"name"`
	Isolation       string           `json:"isolation"`
	Comment         *string          `json:"comment"`
	OwnerGroup      *string          `json:"owner_group"`
	HomeWorkspace   *string          `json:"home_workspace"`
	Location        *string          `json:"location"`
	StorageLocation *string          `json:"storage_location"`
	Bindings        []CatalogBinding `json:"bindings"`
}

type CatalogUpdate struct {
	Isolation *string `json:"isolation,omitempty"`
	Comment   *string `json:"comment,omitempty"`
}

func (c *Client) CreateCatalog(ctx context.Context, in CatalogCreate) (*CatalogInfo, *Response, error) {
	var out CatalogInfo
	r, err := c.Do(ctx, Request{Method: http.MethodPost, Path: "/catalogs", Body: in, Keyed: true}, &out)
	return &out, r, err
}

func (c *Client) GetCatalog(ctx context.Context, name string) (*CatalogInfo, *Response, error) {
	var out CatalogInfo
	r, err := c.Get(ctx, P("catalogs", name), &out)
	return &out, r, err
}

func (c *Client) UpdateCatalog(ctx context.Context, name string, in CatalogUpdate, etag string) (*CatalogInfo, *Response, error) {
	var out CatalogInfo
	r, err := c.Do(ctx, Request{Method: http.MethodPatch, Path: P("catalogs", name), Body: in, IfMatch: etag}, &out)
	return &out, r, err
}

func (c *Client) DeleteCatalog(ctx context.Context, name, etag string) error {
	_, err := c.Do(ctx, Request{Method: http.MethodDelete, Path: P("catalogs", name), IfMatch: etag}, nil)
	return err
}

func (c *Client) ListCatalogs(ctx context.Context) ([]CatalogInfo, error) {
	return ListAll[CatalogInfo](ctx, c, "/catalogs", nil)
}

// Bindings have no single-object GET, so they carry no ETag and are written
// without If-Match (the service answers 400 to If-Match on such a path).

func (c *Client) ListCatalogBindings(ctx context.Context, catalog string) ([]CatalogBinding, error) {
	return ListAll[CatalogBinding](ctx, c, P("catalogs", catalog, "bindings"), nil)
}

func (c *Client) PutCatalogBinding(ctx context.Context, catalog, workspace, binding string) (*CatalogBinding, error) {
	var out CatalogBinding
	_, err := c.Do(ctx, Request{
		Method: http.MethodPut, Path: P("catalogs", catalog, "bindings", workspace),
		Body: map[string]string{"binding": binding},
	}, &out)
	return &out, err
}

func (c *Client) DeleteCatalogBinding(ctx context.Context, catalog, workspace string) error {
	_, err := c.Do(ctx, Request{Method: http.MethodDelete, Path: P("catalogs", catalog, "bindings", workspace)}, nil)
	return err
}

// ---- storage locations ----

type StorageLocationCreate struct {
	Name    string  `json:"name"`
	URL     string  `json:"url"`
	Comment *string `json:"comment,omitempty"`
}

type StorageLocationInfo struct {
	Name     string  `json:"name"`
	URL      string  `json:"url"`
	Comment  *string `json:"comment"`
	Catalogs int     `json:"catalogs"`
	Schemas  int     `json:"schemas"`
}

func (c *Client) CreateStorageLocation(ctx context.Context, in StorageLocationCreate) (*StorageLocationInfo, error) {
	var out StorageLocationInfo
	_, err := c.Do(ctx, Request{Method: http.MethodPost, Path: "/storage-locations", Body: in, Keyed: true}, &out)
	return &out, err
}

func (c *Client) ListStorageLocations(ctx context.Context) ([]StorageLocationInfo, error) {
	return ListAll[StorageLocationInfo](ctx, c, "/storage-locations", nil)
}

// GetStorageLocation finds one location in the list: the contract has no
// single-object GET, so a storage location carries no ETag, and its PATCH and
// DELETE are sent without If-Match (as for catalog bindings). A missing
// location is reported as a 404.
func (c *Client) GetStorageLocation(ctx context.Context, name string) (*StorageLocationInfo, error) {
	all, err := c.ListStorageLocations(ctx)
	if err != nil {
		return nil, err
	}
	for i := range all {
		if all[i].Name == name {
			return &all[i], nil
		}
	}
	return nil, &APIError{Status: http.StatusNotFound, Code: "not_found", Message: "no storage location " + name}
}

// UpdateStorageLocation changes the comment; "" clears it.
func (c *Client) UpdateStorageLocation(ctx context.Context, name, comment string) (*StorageLocationInfo, error) {
	var out StorageLocationInfo
	_, err := c.Do(ctx, Request{Method: http.MethodPatch, Path: P("storage-locations", name),
		Body: map[string]string{"comment": comment}}, &out)
	return &out, err
}

// DeleteStorageLocation is refused (409 location_in_use) while a catalog,
// schema or external volume sits under the location; its grants go with it.
func (c *Client) DeleteStorageLocation(ctx context.Context, name string) error {
	_, err := c.Do(ctx, Request{Method: http.MethodDelete, Path: P("storage-locations", name)}, nil)
	return err
}

type StorageLocationGrant struct {
	Group     string `json:"group"`
	Privilege string `json:"privilege"`
}

type StorageLocationGrantInfo struct {
	Group     string `json:"group"`
	Privilege string `json:"privilege"`
	GrantedBy string `json:"granted_by"`
	GrantedAt string `json:"granted_at"`
}

type StorageLocationPermissions struct {
	Grants []StorageLocationGrantInfo `json:"grants"`
}

func (c *Client) GetStorageLocationPermissions(ctx context.Context, name string) (*StorageLocationPermissions, *Response, error) {
	var out StorageLocationPermissions
	r, err := c.Get(ctx, P("storage-locations", name, "permissions"), &out)
	return &out, r, err
}

// PutStorageLocationPermissions replaces the whole grant set, under If-Match.
func (c *Client) PutStorageLocationPermissions(ctx context.Context, name string, grants []StorageLocationGrant, etag string) (*StorageLocationPermissions, *Response, error) {
	if grants == nil {
		grants = []StorageLocationGrant{}
	}
	var out StorageLocationPermissions
	r, err := c.Do(ctx, Request{
		Method: http.MethodPut, Path: P("storage-locations", name, "permissions"),
		Body: map[string]any{"grants": grants}, IfMatch: etag,
	}, &out)
	return &out, r, err
}

// ---- schemas ----

type SchemaCreate struct {
	Name         string  `json:"name"`
	LocationName *string `json:"location_name,omitempty"`
}

type SchemaInfo struct {
	Name         string  `json:"name"`
	CatalogName  string  `json:"catalog_name"`
	FullName     string  `json:"full_name"`
	LocationName *string `json:"location_name"`
	StorageRoot  *string `json:"storage_root"`
}

func schemasPath(ws, catalog string) string {
	return P("workspaces", ws, "catalogs", catalog, "schemas")
}

func (c *Client) CreateSchema(ctx context.Context, ws, catalog string, in SchemaCreate) (*SchemaInfo, *Response, error) {
	var out SchemaInfo
	r, err := c.Do(ctx, Request{Method: http.MethodPost, Path: schemasPath(ws, catalog), Body: in, Keyed: true}, &out)
	return &out, r, err
}

func (c *Client) GetSchema(ctx context.Context, ws, catalog, name string) (*SchemaInfo, *Response, error) {
	var out SchemaInfo
	r, err := c.Get(ctx, schemasPath(ws, catalog)+P(name), &out)
	return &out, r, err
}

// DeleteSchema drops a schema. Without force the service refuses a schema
// that holds tables (TF-5); force sends the schema's name as `confirm`, which
// is the service's own "yes, drop it with its tables".
func (c *Client) DeleteSchema(ctx context.Context, ws, catalog, name, etag string, force bool) error {
	var q url.Values
	if force {
		q = url.Values{"confirm": {name}}
	}
	_, err := c.Do(ctx, Request{Method: http.MethodDelete, Path: schemasPath(ws, catalog) + P(name), Query: q, IfMatch: etag}, nil)
	return err
}

func (c *Client) ListSchemas(ctx context.Context, ws, catalog string) ([]SchemaInfo, error) {
	return ListAll[SchemaInfo](ctx, c, schemasPath(ws, catalog), nil)
}

// ---- volumes ----

type VolumeCreate struct {
	Name       string  `json:"name"`
	Comment    *string `json:"comment,omitempty"`
	OwnerGroup *string `json:"owner_group,omitempty"`
	// VolumeType is MANAGED (the service default) or EXTERNAL; an EXTERNAL
	// volume sits over StoragePath below StorageLocation (catalog 1.13).
	VolumeType      string  `json:"volume_type,omitempty"`
	StorageLocation *string `json:"storage_location,omitempty"`
	StoragePath     *string `json:"storage_path,omitempty"`
}

type VolumeInfo struct {
	VolumeID    string `json:"volume_id"`
	Name        string `json:"name"`
	CatalogName string `json:"catalog_name"`
	SchemaName  string `json:"schema_name"`
	FullName    string `json:"full_name"`
	VolumeType  string `json:"volume_type"`
	// StorageLocation and StoragePath are set for an EXTERNAL volume only.
	StorageLocation *string `json:"storage_location"`
	StoragePath     *string `json:"storage_path"`
	Comment         *string `json:"comment"`
	OwnerGroup      *string `json:"owner_group"`
	ReadOnly        bool    `json:"read_only"`
	CreatedAt       string  `json:"created_at"`
	CreatedBy       string  `json:"created_by"`
}

type VolumeFile struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Kind string `json:"kind"`
}

func volumesPath(ws, catalog, schema string) string {
	return schemasPath(ws, catalog) + P(schema, "volumes")
}

// CreateVolume is not keyed in the contract, so it is never retried.
func (c *Client) CreateVolume(ctx context.Context, ws, catalog, schema string, in VolumeCreate) (*VolumeInfo, *Response, error) {
	var out VolumeInfo
	r, err := c.Do(ctx, Request{Method: http.MethodPost, Path: volumesPath(ws, catalog, schema), Body: in}, &out)
	return &out, r, err
}

func (c *Client) GetVolume(ctx context.Context, ws, catalog, schema, name string) (*VolumeInfo, *Response, error) {
	var out VolumeInfo
	r, err := c.Get(ctx, volumesPath(ws, catalog, schema)+P(name), &out)
	return &out, r, err
}

// ListVolumeFiles lists the top level of a volume (not paged).
func (c *Client) ListVolumeFiles(ctx context.Context, ws, catalog, schema, name string) ([]VolumeFile, error) {
	var out struct {
		Items []VolumeFile `json:"items"`
	}
	_, err := c.Get(ctx, volumesPath(ws, catalog, schema)+P(name, "files"), &out)
	return out.Items, err
}

// DeleteVolume: the service always requires `confirm` (the volume's name);
// the provider guards non-empty volumes itself (see the volume resource).
func (c *Client) DeleteVolume(ctx context.Context, ws, catalog, schema, name, etag string) error {
	_, err := c.Do(ctx, Request{
		Method: http.MethodDelete, Path: volumesPath(ws, catalog, schema) + P(name),
		Query: url.Values{"confirm": {name}}, IfMatch: etag,
	}, nil)
	return err
}

func (c *Client) ListVolumes(ctx context.Context, ws, catalog, schema string) ([]VolumeInfo, error) {
	return ListAll[VolumeInfo](ctx, c, volumesPath(ws, catalog, schema), nil)
}

// ---- permissions (governance service) ----

type PrivilegeAssignment struct {
	Principal     string   `json:"principal"`
	Privileges    []string `json:"privileges"`
	InheritedFrom *string  `json:"inherited_from"`
}

type PermissionsInfo struct {
	SecurableType        string                `json:"securable_type"`
	FullName             string                `json:"full_name"`
	Owner                *string               `json:"owner"`
	PrivilegeAssignments []PrivilegeAssignment `json:"privilege_assignments"`
	ValidPrivileges      []string              `json:"valid_privileges"`
}

type PermissionsChange struct {
	Principal string   `json:"principal"`
	Add       []string `json:"add,omitempty"`
	Remove    []string `json:"remove,omitempty"`
}

func permissionsPath(ws, securableType, fullName string) string {
	return P("workspaces", ws, "permissions", securableType, fullName)
}

func (c *Client) GetPermissions(ctx context.Context, ws, securableType, fullName string) (*PermissionsInfo, *Response, error) {
	var out PermissionsInfo
	r, err := c.Get(ctx, permissionsPath(ws, securableType, fullName), &out)
	return &out, r, err
}

func (c *Client) UpdatePermissions(ctx context.Context, ws, securableType, fullName string, changes []PermissionsChange, etag string) (*PermissionsInfo, *Response, error) {
	var out PermissionsInfo
	r, err := c.Do(ctx, Request{
		Method: http.MethodPatch, Path: permissionsPath(ws, securableType, fullName),
		Body: map[string]any{"changes": changes}, IfMatch: etag,
	}, &out)
	return &out, r, err
}

// ---- projects ----

type ProjectCreate struct {
	Slug        string  `json:"slug"`
	Name        string  `json:"name,omitempty"`
	Description string  `json:"description,omitempty"`
	OwnerGroup  *string `json:"owner_group,omitempty"`
	GitURL      *string `json:"git_url,omitempty"`
	Branch      string  `json:"branch,omitempty"`
	Template    *string `json:"template,omitempty"`
}

type ProjectInfo struct {
	ID            string  `json:"id"`
	Slug          string  `json:"slug"`
	Name          string  `json:"name"`
	Description   string  `json:"description"`
	GitURL        *string `json:"git_url"`
	DefaultBranch string  `json:"default_branch"`
	OwnerGroup    *string `json:"owner_group"`
	Personal      bool    `json:"personal"`
	CreatedAt     string  `json:"created_at"`
	CreatedBy     *string `json:"created_by"`
	Type          string  `json:"type"`
	Template      *string `json:"template"`
	JobCount      int64   `json:"job_count"`
}

func projectsPath(ws string) string { return P("workspaces", ws, "projects") }

func (c *Client) CreateProject(ctx context.Context, ws string, in ProjectCreate) (*ProjectInfo, *Response, error) {
	var out ProjectInfo
	r, err := c.Do(ctx, Request{Method: http.MethodPost, Path: projectsPath(ws), Body: in, Keyed: true}, &out)
	return &out, r, err
}

func (c *Client) GetProject(ctx context.Context, ws, slug string) (*ProjectInfo, *Response, error) {
	var out ProjectInfo
	r, err := c.Get(ctx, projectsPath(ws)+P(slug), &out)
	return &out, r, err
}

// DeleteProject: the service requires `confirm` (the slug again).
func (c *Client) DeleteProject(ctx context.Context, ws, slug, etag string) error {
	_, err := c.Do(ctx, Request{
		Method: http.MethodDelete, Path: projectsPath(ws) + P(slug),
		Query: url.Values{"confirm": {slug}}, IfMatch: etag,
	}, nil)
	return err
}

func (c *Client) ListProjects(ctx context.Context, ws string) ([]ProjectInfo, error) {
	return ListAll[ProjectInfo](ctx, c, projectsPath(ws), nil)
}

// ---- jobs ----

type JobInfo struct {
	Name           string   `json:"name"`
	Description    *string  `json:"description"`
	RunAs          string   `json:"run_as"`
	Owner          string   `json:"owner"`
	Deployed       bool     `json:"deployed"`
	Enabled        bool     `json:"enabled"`
	DisabledReason *string  `json:"disabled_reason"`
	Schedule       *string  `json:"schedule"`
	Timezone       *string  `json:"timezone"`
	Triggers       []string `json:"triggers"`
	Tasks          int64    `json:"tasks"`
	CommitSHA      *string  `json:"commit_sha"`
	Target         *string  `json:"target"`
}

func jobsPath(ws, project string) string { return projectsPath(ws) + P(project, "jobs") }

func (c *Client) GetJob(ctx context.Context, ws, project, name string) (*JobInfo, *Response, error) {
	var out JobInfo
	r, err := c.Get(ctx, jobsPath(ws, project)+P(name), &out)
	return &out, r, err
}

func (c *Client) UpdateJob(ctx context.Context, ws, project, name string, enabled bool, etag string) (*JobInfo, *Response, error) {
	var out JobInfo
	r, err := c.Do(ctx, Request{
		Method: http.MethodPatch, Path: jobsPath(ws, project) + P(name),
		Body: map[string]bool{"enabled": enabled}, IfMatch: etag,
	}, &out)
	return &out, r, err
}

func (c *Client) ListJobs(ctx context.Context, ws, project string) ([]JobInfo, error) {
	return ListAll[JobInfo](ctx, c, jobsPath(ws, project), nil)
}

// ---- project service principals ----

// PrincipalInfo is a project's service principal (PrincipalOut). Exists is
// false when the project has none; the GET still answers 200.
type PrincipalInfo struct {
	Exists        bool     `json:"exists"`
	ClientID      *string  `json:"client_id"`
	Username      *string  `json:"username"`
	Groups        []string `json:"groups"`
	CreatedBy     *string  `json:"created_by"`
	CreatedAt     *string  `json:"created_at"`
	LastUsedAt    *string  `json:"last_used_at"`
	AllowedGroups []string `json:"allowed_groups"`
	Available     bool     `json:"available"`
	CannotRun     *string  `json:"cannot_run"`
}

func principalPath(ws, project string) string { return projectsPath(ws) + P(project) + "/principal" }

func (c *Client) GetPrincipal(ctx context.Context, ws, project string) (*PrincipalInfo, *Response, error) {
	var out PrincipalInfo
	r, err := c.Get(ctx, principalPath(ws, project), &out)
	return &out, r, err
}

// CreatePrincipal: PUT, but a create (a second one is 409) with no
// Idempotency-Key in the contract, so it is sent once.
func (c *Client) CreatePrincipal(ctx context.Context, ws, project string, groups []string) (*PrincipalInfo, *Response, error) {
	var out PrincipalInfo
	r, err := c.Do(ctx, Request{
		Method: http.MethodPut, Path: principalPath(ws, project),
		Body: map[string][]string{"groups": groups}, Once: true,
	}, &out)
	return &out, r, err
}

// DeletePrincipal answers 200 with how many jobs stopped (JobsRevokedOut).
func (c *Client) DeletePrincipal(ctx context.Context, ws, project, etag string) (int64, error) {
	var out struct {
		Stopped int64 `json:"stopped"`
	}
	_, err := c.Do(ctx, Request{Method: http.MethodDelete, Path: principalPath(ws, project), IfMatch: etag}, &out)
	return out.Stopped, err
}
