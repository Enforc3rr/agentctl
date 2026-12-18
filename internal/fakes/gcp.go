// Package fakes holds in-memory fakes of the GCP, GitHub and Kubernetes APIs
// that agentctl's modules call. They are used by unit tests and by the
// fakecloud binary for end-to-end tests of the real CLI. They are
// http.Handlers (NewGCP, NewGitHub, NewKube); production code must not import
// this package.
package fakes

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// GCP fakes the IAM, Cloud Resource Manager and IAM Credentials APIs on one
// server (point iam_endpoint, crm_endpoint and iamcredentials_endpoint at it).
type GCP struct {
	mu       sync.Mutex
	SAs      map[string]map[string]bool // project -> email -> exists
	Policies map[string]*gcpPolicy      // project -> policy
	Descs    map[string]string          // email -> description
	Roles    []GCPRole
	Token    string // required bearer token; "" accepts any
	Requests []string
	SetCalls int
	// SetLag makes the next N setIamPolicy calls that name an existing service
	// account answer "does not exist", like GCP right after creating one.
	SetLag   int
	tokenSeq int
	// DeniedPerms are permissions testIamPermissions leaves out of its answer.
	DeniedPerms map[string]bool
	// Projects, when set, are the only projects that exist: testIamPermissions
	// on any other answers 403, like the real API for an unknown or
	// inaccessible project.
	Projects map[string]bool
	// Tested records "project:permission,..." per testIamPermissions call.
	Tested []string
}

// GCPRole is a predefined role in the fake catalogue.
type GCPRole struct {
	Name        string `json:"name"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Stage       string `json:"stage,omitempty"`
}

type gcpBinding struct {
	Role      string          `json:"role"`
	Members   []string        `json:"members"`
	Condition json.RawMessage `json:"condition,omitempty"`
}

type gcpPolicy struct {
	Version  int          `json:"version"`
	Etag     string       `json:"etag"`
	Bindings []gcpBinding `json:"bindings,omitempty"`
}

// NewGCP returns a fake with a small predefined-role catalogue.
func NewGCP() *GCP {
	g := &GCP{SAs: map[string]map[string]bool{}, Policies: map[string]*gcpPolicy{}, Descs: map[string]string{}}
	for _, r := range []struct{ n, t string }{
		{"roles/viewer", "Viewer"}, {"roles/editor", "Editor"}, {"roles/owner", "Owner"},
		{"roles/storage.objectViewer", "Storage Object Viewer"}, {"roles/storage.objectAdmin", "Storage Object Admin"},
		{"roles/storage.admin", "Storage Admin"}, {"roles/bigquery.dataViewer", "BigQuery Data Viewer"},
		{"roles/bigquery.dataEditor", "BigQuery Data Editor"}, {"roles/bigquery.jobUser", "BigQuery Job User"},
		{"roles/pubsub.publisher", "Pub/Sub Publisher"}, {"roles/pubsub.subscriber", "Pub/Sub Subscriber"},
		{"roles/secretmanager.secretAccessor", "Secret Manager Secret Accessor"}, {"roles/logging.viewer", "Logs Viewer"},
		{"roles/run.invoker", "Cloud Run Invoker"}, {"roles/compute.viewer", "Compute Viewer"},
	} {
		g.Roles = append(g.Roles, GCPRole{Name: r.n, Title: r.t, Description: "Fake description of " + r.t, Stage: "GA"})
	}
	return g
}

func (g *GCP) policy(project string) *gcpPolicy {
	p := g.Policies[project]
	if p == nil {
		p = &gcpPolicy{Version: 1, Etag: "BwE1", Bindings: []gcpBinding{{Role: "roles/owner", Members: []string{"user:admin@example.com"}}}}
		g.Policies[project] = p
	}
	return p
}

// Members returns the roles that member holds in project (for tests).
func (g *GCP) Members(project, member string) []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	var out []string
	for _, b := range g.policy(project).Bindings {
		for _, m := range b.Members {
			if m == member {
				out = append(out, b.Role)
			}
		}
	}
	sort.Strings(out)
	return out
}

// AddSA creates a service account with the given description (tests).
func (g *GCP) AddSA(project, email, desc string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.SAs[project] == nil {
		g.SAs[project] = map[string]bool{}
	}
	g.SAs[project][email] = true
	g.Descs[email] = desc
}

// HasSA reports whether the service account exists.
func (g *GCP) HasSA(project, email string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.SAs[project][email]
}

func gerr(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": code, "message": msg}})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func (g *GCP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.Requests = append(g.Requests, r.Method+" "+r.URL.Path)
	auth := r.Header.Get("Authorization")
	if !strings.HasPrefix(auth, "Bearer ") || (g.Token != "" && auth != "Bearer "+g.Token) {
		gerr(w, 401, "Request had invalid authentication credentials.")
		return
	}
	path := r.URL.EscapedPath()
	body, _ := io.ReadAll(r.Body)
	seg := strings.Split(strings.Trim(path, "/"), "/")
	for i := range seg {
		seg[i], _ = url.PathUnescape(seg[i])
	}
	switch {
	// GET /v1/roles
	case r.Method == "GET" && len(seg) == 2 && seg[0] == "v1" && seg[1] == "roles":
		g.listRoles(w, r)
	// GET /v1/projects/P/roles (custom roles)
	case r.Method == "GET" && len(seg) == 4 && seg[1] == "projects" && seg[3] == "roles":
		writeJSON(w, map[string]any{"roles": []GCPRole{{Name: "projects/" + seg[2] + "/roles/agentctlCustom", Title: "Custom fake role", Description: "A project custom role"}}})
	// POST /v1/projects/P/serviceAccounts
	case r.Method == "POST" && len(seg) == 4 && seg[1] == "projects" && seg[3] == "serviceAccounts":
		var req struct {
			AccountID      string `json:"accountId"`
			ServiceAccount struct {
				Description string `json:"description"`
			} `json:"serviceAccount"`
		}
		_ = json.Unmarshal(body, &req)
		if len(req.AccountID) < 6 || len(req.AccountID) > 30 {
			gerr(w, 400, "accountId must be 6-30 characters: "+req.AccountID)
			return
		}
		email := req.AccountID + "@" + seg[2] + ".iam.gserviceaccount.com"
		if g.SAs[seg[2]] == nil {
			g.SAs[seg[2]] = map[string]bool{}
		}
		if g.SAs[seg[2]][email] {
			gerr(w, 409, "Service account "+req.AccountID+" already exists within project "+seg[2]+".")
			return
		}
		g.SAs[seg[2]][email] = true
		g.Descs[email] = req.ServiceAccount.Description
		writeJSON(w, map[string]any{"name": "projects/" + seg[2] + "/serviceAccounts/" + email, "email": email, "projectId": seg[2]})
	// GET/DELETE /v1/projects/P/serviceAccounts/EMAIL
	case len(seg) == 5 && seg[1] == "projects" && seg[3] == "serviceAccounts" && (r.Method == "GET" || r.Method == "DELETE"):
		if !g.SAs[seg[2]][seg[4]] {
			gerr(w, 404, "Unknown service account")
			return
		}
		if r.Method == "DELETE" {
			delete(g.SAs[seg[2]], seg[4])
			writeJSON(w, map[string]any{})
			return
		}
		writeJSON(w, map[string]any{"email": seg[4], "projectId": seg[2], "description": g.Descs[seg[4]]})
	// POST /v1/projects/P:testIamPermissions
	case r.Method == "POST" && len(seg) == 3 && seg[0] == "v1" && seg[1] == "projects" && strings.HasSuffix(seg[2], ":testIamPermissions"):
		var req struct {
			Permissions []string `json:"permissions"`
		}
		if err := json.Unmarshal(body, &req); err != nil {
			gerr(w, 400, err.Error())
			return
		}
		if len(req.Permissions) == 0 {
			gerr(w, 400, "Invalid JSON payload received. permissions: at least one permission is required.")
			return
		}
		if len(req.Permissions) > 100 {
			gerr(w, 400, "Too many permissions: at most 100 per request.")
			return
		}
		granted := []string{}
		for _, p := range req.Permissions {
			if strings.Count(p, ".") < 2 || strings.ContainsAny(p, " /") {
				gerr(w, 400, "Invalid permission name: "+p)
				return
			}
			if !g.DeniedPerms[p] {
				granted = append(granted, p)
			}
		}
		project := strings.TrimSuffix(seg[2], ":testIamPermissions")
		if len(g.Projects) > 0 && !g.Projects[project] {
			gerr(w, 403, "The caller does not have permission")
			return
		}
		g.Tested = append(g.Tested, project+":"+strings.Join(req.Permissions, ","))
		// Like the real API, an empty result is simply absent from the JSON.
		if len(granted) == 0 {
			writeJSON(w, map[string]any{})
			return
		}
		writeJSON(w, map[string]any{"permissions": granted})
	// POST /v1/projects/P:getIamPolicy | :setIamPolicy
	case r.Method == "POST" && len(seg) == 3 && seg[1] == "projects" && strings.HasSuffix(seg[2], ":getIamPolicy"):
		writeJSON(w, g.policy(strings.TrimSuffix(seg[2], ":getIamPolicy")))
	case r.Method == "POST" && len(seg) == 3 && seg[1] == "projects" && strings.HasSuffix(seg[2], ":setIamPolicy"):
		project := strings.TrimSuffix(seg[2], ":setIamPolicy")
		var req struct {
			Policy gcpPolicy `json:"policy"`
		}
		if err := json.Unmarshal(body, &req); err != nil {
			gerr(w, 400, err.Error())
			return
		}
		cur := g.policy(project)
		if req.Policy.Etag != cur.Etag {
			gerr(w, 409, "There were concurrent policy changes. Please retry the whole read-modify-write with exponential backoff.")
			return
		}
		for _, b := range req.Policy.Bindings {
			for _, m := range b.Members {
				if strings.HasPrefix(m, "serviceAccount:") {
					email := strings.TrimPrefix(m, "serviceAccount:")
					parts := strings.SplitN(email, "@", 2)
					if len(parts) == 2 && strings.HasSuffix(parts[1], ".iam.gserviceaccount.com") {
						proj := strings.TrimSuffix(parts[1], ".iam.gserviceaccount.com")
						if g.SAs[proj][email] && g.SetLag > 0 {
							g.SetLag--
							gerr(w, 400, "Service account "+email+" does not exist.")
							return
						}
						if !g.SAs[proj][email] {
							gerr(w, 400, "Service account "+email+" does not exist.")
							return
						}
					}
				}
			}
		}
		g.SetCalls++
		n, _ := strconv.Atoi(strings.TrimPrefix(cur.Etag, "BwE"))
		req.Policy.Etag = "BwE" + strconv.Itoa(n+1)
		if req.Policy.Version == 0 {
			req.Policy.Version = 1
		}
		g.Policies[project] = &req.Policy
		writeJSON(w, req.Policy)
	// POST /v1/projects/-/serviceAccounts/EMAIL:generateAccessToken
	case r.Method == "POST" && len(seg) == 5 && seg[3] == "serviceAccounts" && strings.HasSuffix(seg[4], ":generateAccessToken"):
		email := strings.TrimSuffix(seg[4], ":generateAccessToken")
		found := false
		for _, sas := range g.SAs {
			if sas[email] {
				found = true
			}
		}
		if !found {
			gerr(w, 404, "Not found; Gaia id not found for email "+email)
			return
		}
		var req struct {
			Lifetime string   `json:"lifetime"`
			Scope    []string `json:"scope"`
		}
		_ = json.Unmarshal(body, &req)
		d, err := time.ParseDuration(req.Lifetime)
		if err != nil || len(req.Scope) == 0 {
			gerr(w, 400, "bad lifetime or scope")
			return
		}
		g.tokenSeq++
		writeJSON(w, map[string]any{"accessToken": fmt.Sprintf("ya29.fake-%s-%d", strings.SplitN(email, "@", 2)[0], g.tokenSeq), "expireTime": time.Now().Add(d).UTC().Format(time.RFC3339)})
	default:
		gerr(w, 404, "fake gcp: no route for "+r.Method+" "+path)
	}
}

func (g *GCP) listRoles(w http.ResponseWriter, r *http.Request) {
	size, _ := strconv.Atoi(r.URL.Query().Get("pageSize"))
	if size <= 0 || size > 5 {
		size = 5 // small pages so clients must follow nextPageToken
	}
	start, _ := strconv.Atoi(r.URL.Query().Get("pageToken"))
	end := start + size
	if end > len(g.Roles) {
		end = len(g.Roles)
	}
	out := map[string]any{"roles": g.Roles[start:end]}
	if end < len(g.Roles) {
		out["nextPageToken"] = strconv.Itoa(end)
	}
	writeJSON(w, out)
}
