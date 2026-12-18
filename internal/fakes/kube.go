package fakes

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Kube fakes a Kubernetes API server: ServiceAccounts, Roles, RoleBindings,
// ClusterRoles, TokenRequest and discovery.
type Kube struct {
	mu      sync.Mutex
	Token   string                               // admin bearer token
	objects map[string]map[string]map[string]any // collection path -> name -> object
	rv      int
	tokSeq  int
	// SATokens maps issued ServiceAccount tokens to "ns/name".
	SATokens map[string]string
	// EmptyToken makes TokenRequest answer success with no token.
	EmptyToken bool
	// DenyReview lists "verb resource" pairs (such as "create rolebindings")
	// that SelfSubjectAccessReview answers allowed: false.
	DenyReview []string
	// ScopedTo makes the identity namespace-scoped: reviews are allowed only
	// in that namespace (never cluster-wide, which has an empty namespace).
	ScopedTo string
	// Reviews records the "verb group/resource" of each review (for tests).
	Reviews []string
}

// NewKube returns a fake cluster with namespace default and ClusterRoles view, edit, admin.
func NewKube(token string) *Kube {
	k := &Kube{Token: token, objects: map[string]map[string]map[string]any{}, SATokens: map[string]string{}}
	cr := "/apis/rbac.authorization.k8s.io/v1/clusterroles"
	k.put(cr, "view", map[string]any{"kind": "ClusterRole", "metadata": map[string]any{"name": "view"}, "rules": []any{
		map[string]any{"apiGroups": []any{""}, "resources": []any{"pods", "services", "configmaps"}, "verbs": []any{"get", "list", "watch"}},
		map[string]any{"apiGroups": []any{"apps"}, "resources": []any{"deployments"}, "verbs": []any{"get", "list", "watch"}},
	}})
	k.put(cr, "edit", map[string]any{"kind": "ClusterRole", "metadata": map[string]any{"name": "edit"}, "rules": []any{
		map[string]any{"apiGroups": []any{"", "apps"}, "resources": []any{"pods", "deployments", "services"}, "verbs": []any{"get", "list", "watch", "create", "update", "patch", "delete"}},
	}})
	k.put(cr, "admin", map[string]any{"kind": "ClusterRole", "metadata": map[string]any{"name": "admin"}, "rules": []any{
		map[string]any{"apiGroups": []any{"*"}, "resources": []any{"*"}, "verbs": []any{"*"}},
	}})
	return k
}

func (k *Kube) put(coll, name string, obj map[string]any) {
	if k.objects[coll] == nil {
		k.objects[coll] = map[string]map[string]any{}
	}
	k.rv++
	md, _ := obj["metadata"].(map[string]any)
	if md == nil {
		md = map[string]any{}
		obj["metadata"] = md
	}
	md["name"] = name
	md["resourceVersion"] = strconv.Itoa(k.rv)
	k.objects[coll][name] = obj
}

// Get returns a stored object (for tests), or nil.
func (k *Kube) Get(coll, name string) map[string]any {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.objects[coll][name]
}

// Names lists object names in a collection, sorted (for tests).
func (k *Kube) Names(coll string) []string {
	k.mu.Lock()
	defer k.mu.Unlock()
	var out []string
	for n := range k.objects[coll] {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// WriteKubeconfig writes a kubeconfig pointing at server with the admin token.
func (k *Kube) WriteKubeconfig(path, server string) error {
	kc := fmt.Sprintf(`apiVersion: v1
kind: Config
current-context: fake
clusters:
- name: fake
  cluster:
    server: %s
contexts:
- name: fake
  context:
    cluster: fake
    user: admin
    namespace: default
users:
- name: admin
  user:
    token: %s
`, server, k.Token)
	return os.WriteFile(path, []byte(kc), 0o600)
}

func kerr(w http.ResponseWriter, code int, reason, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]any{"kind": "Status", "apiVersion": "v1", "status": "Failure", "message": msg, "reason": reason, "code": code})
}

var kubeDiscovery = map[string]any{
	"/version": map[string]any{"major": "1", "minor": "30", "gitVersion": "v1.30.0-fake"},
	"/api/v1": map[string]any{"kind": "APIResourceList", "groupVersion": "v1", "resources": []any{
		res("pods", "Pod", true, "create", "delete", "get", "list", "patch", "update", "watch"),
		res("pods/log", "Pod", true, "get"),
		res("pods/exec", "PodExecOptions", true, "create", "get"),
		res("services", "Service", true, "create", "delete", "get", "list", "patch", "update", "watch"),
		res("configmaps", "ConfigMap", true, "create", "delete", "get", "list", "patch", "update", "watch"),
		res("secrets", "Secret", true, "create", "delete", "get", "list", "patch", "update", "watch"),
		res("serviceaccounts", "ServiceAccount", true, "create", "delete", "get", "list", "patch", "update", "watch"),
		res("serviceaccounts/token", "TokenRequest", true, "create"),
		res("namespaces", "Namespace", false, "create", "delete", "get", "list", "patch", "update", "watch"),
		res("nodes", "Node", false, "get", "list", "watch"),
	}},
	"/apis": map[string]any{"kind": "APIGroupList", "groups": []any{
		map[string]any{"name": "apps", "preferredVersion": map[string]any{"groupVersion": "apps/v1", "version": "v1"}},
		map[string]any{"name": "rbac.authorization.k8s.io", "preferredVersion": map[string]any{"groupVersion": "rbac.authorization.k8s.io/v1", "version": "v1"}},
		map[string]any{"name": "metrics.k8s.io", "preferredVersion": map[string]any{"groupVersion": "metrics.k8s.io/v1beta1", "version": "v1beta1"}},
	}},
	"/apis/apps/v1": map[string]any{"kind": "APIResourceList", "groupVersion": "apps/v1", "resources": []any{
		res("deployments", "Deployment", true, "create", "delete", "get", "list", "patch", "update", "watch"),
		res("deployments/scale", "Scale", true, "get", "patch", "update"),
		res("statefulsets", "StatefulSet", true, "create", "delete", "get", "list", "patch", "update", "watch"),
	}},
	"/apis/rbac.authorization.k8s.io/v1": map[string]any{"kind": "APIResourceList", "groupVersion": "rbac.authorization.k8s.io/v1", "resources": []any{
		res("roles", "Role", true, "create", "delete", "get", "list", "patch", "update", "watch"),
		res("rolebindings", "RoleBinding", true, "create", "delete", "get", "list", "patch", "update", "watch"),
		res("clusterroles", "ClusterRole", false, "create", "delete", "get", "list", "patch", "update", "watch"),
	}},
	// metrics.k8s.io is listed but down (503), like a broken aggregated API.
}

func res(name, kind string, namespaced bool, verbs ...string) map[string]any {
	vs := []any{}
	for _, v := range verbs {
		vs = append(vs, v)
	}
	return map[string]any{"name": name, "kind": kind, "namespaced": namespaced, "verbs": vs}
}

func (k *Kube) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	k.mu.Lock()
	defer k.mu.Unlock()
	// Like a real cluster, /version needs no credentials.
	if r.URL.Path == "/version" && r.Method == "GET" {
		writeJSON(w, kubeDiscovery["/version"])
		return
	}
	if r.Header.Get("Authorization") != "Bearer "+k.Token {
		kerr(w, 401, "Unauthorized", "Unauthorized")
		return
	}
	p := strings.TrimRight(r.URL.Path, "/")
	if d, ok := kubeDiscovery[p]; ok && r.Method == "GET" {
		writeJSON(w, d)
		return
	}
	if p == "/apis/metrics.k8s.io/v1beta1" {
		kerr(w, 503, "ServiceUnavailable", "the server is currently unable to handle the request")
		return
	}
	if p == "/apis/authorization.k8s.io/v1/selfsubjectaccessreviews" && r.Method == "POST" {
		k.review(w, r)
		return
	}
	seg := strings.Split(strings.Trim(p, "/"), "/")
	// TokenRequest: /api/v1/namespaces/NS/serviceaccounts/NAME/token
	if r.Method == "POST" && len(seg) == 7 && seg[4] == "serviceaccounts" && seg[6] == "token" {
		coll := "/" + strings.Join(seg[:5], "/")
		if k.objects[coll][seg[5]] == nil {
			kerr(w, 404, "NotFound", fmt.Sprintf(`serviceaccounts "%s" not found`, seg[5]))
			return
		}
		var req struct {
			Spec struct {
				ExpirationSeconds int `json:"expirationSeconds"`
			} `json:"spec"`
		}
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &req)
		if req.Spec.ExpirationSeconds < 600 {
			kerr(w, 422, "Invalid", "spec.expirationSeconds: may not specify a duration less than 10 minutes")
			return
		}
		k.tokSeq++
		tok := fmt.Sprintf("fake-sa-token-%s-%s-%d", seg[3], seg[5], k.tokSeq)
		k.SATokens[tok] = seg[3] + "/" + seg[5]
		if k.EmptyToken {
			tok = ""
		}
		w.WriteHeader(201)
		writeJSON(w, map[string]any{"kind": "TokenRequest", "apiVersion": "authentication.k8s.io/v1", "status": map[string]any{
			"token": tok, "expirationTimestamp": time.Now().Add(time.Duration(req.Spec.ExpirationSeconds) * time.Second).UTC().Format(time.RFC3339)}})
		return
	}
	coll, name, ok := splitObjectPath(seg)
	if !ok {
		kerr(w, 404, "NotFound", "the server could not find the requested resource")
		return
	}
	kind := kindOf(coll)
	switch r.Method {
	case "GET":
		if name == "" {
			sel := r.URL.Query().Get("labelSelector")
			var items []any
			var names []string
			for n := range k.objects[coll] {
				names = append(names, n)
			}
			sort.Strings(names)
			for _, n := range names {
				o := k.objects[coll][n]
				if matchLabels(o, sel) {
					items = append(items, o)
				}
			}
			if items == nil {
				items = []any{}
			}
			writeJSON(w, map[string]any{"kind": kind + "List", "items": items})
			return
		}
		o := k.objects[coll][name]
		if o == nil {
			kerr(w, 404, "NotFound", fmt.Sprintf(`%s "%s" not found`, plural(coll), name))
			return
		}
		writeJSON(w, o)
	case "POST":
		if name != "" {
			kerr(w, 405, "MethodNotAllowed", "POST to a named object")
			return
		}
		obj, err := readObj(r)
		if err != nil {
			kerr(w, 400, "BadRequest", err.Error())
			return
		}
		md, _ := obj["metadata"].(map[string]any)
		n, _ := md["name"].(string)
		if n == "" {
			kerr(w, 422, "Invalid", "metadata.name: Required value")
			return
		}
		if len(n) > 63 && kind != "ServiceAccount" {
			kerr(w, 422, "Invalid", "metadata.name: must be no more than 63 characters")
			return
		}
		if k.objects[coll][n] != nil {
			kerr(w, 409, "AlreadyExists", fmt.Sprintf(`%s "%s" already exists`, plural(coll), n))
			return
		}
		if kind == "RoleBinding" {
			if msg := k.checkRoleRef(coll, obj); msg != "" {
				kerr(w, 422, "Invalid", msg)
				return
			}
		}
		k.put(coll, n, obj)
		w.WriteHeader(201)
		writeJSON(w, obj)
	case "PUT":
		cur := k.objects[coll][name]
		if cur == nil {
			kerr(w, 404, "NotFound", fmt.Sprintf(`%s "%s" not found`, plural(coll), name))
			return
		}
		obj, err := readObj(r)
		if err != nil {
			kerr(w, 400, "BadRequest", err.Error())
			return
		}
		md, _ := obj["metadata"].(map[string]any)
		curMD := cur["metadata"].(map[string]any)
		if rv, _ := md["resourceVersion"].(string); rv != "" && rv != curMD["resourceVersion"] {
			kerr(w, 409, "Conflict", "the object has been modified; please apply your changes to the latest version and try again")
			return
		}
		if kind == "RoleBinding" && !reflect.DeepEqual(obj["roleRef"], cur["roleRef"]) {
			kerr(w, 422, "Invalid", "roleRef: Invalid value: cannot change roleRef")
			return
		}
		k.put(coll, name, obj)
		writeJSON(w, obj)
	case "DELETE":
		if k.objects[coll][name] == nil {
			kerr(w, 404, "NotFound", fmt.Sprintf(`%s "%s" not found`, plural(coll), name))
			return
		}
		delete(k.objects[coll], name)
		writeJSON(w, map[string]any{"kind": "Status", "status": "Success"})
	default:
		kerr(w, 405, "MethodNotAllowed", r.Method)
	}
}

func (k *Kube) checkRoleRef(coll string, obj map[string]any) string {
	ref, _ := obj["roleRef"].(map[string]any)
	if ref == nil {
		return "roleRef: Required value"
	}
	if ref["kind"] == "ClusterRole" {
		if k.objects["/apis/rbac.authorization.k8s.io/v1/clusterroles"][fmt.Sprint(ref["name"])] == nil {
			// Real clusters accept dangling refs; the fake does too but tests can see it.
			return ""
		}
	}
	return ""
}

// splitObjectPath maps /api/v1/namespaces/NS/serviceaccounts[/NAME],
// /apis/rbac.authorization.k8s.io/v1/namespaces/NS/(roles|rolebindings)[/NAME]
// and /apis/rbac.authorization.k8s.io/v1/clusterroles[/NAME].
func splitObjectPath(seg []string) (coll, name string, ok bool) {
	switch {
	case len(seg) >= 5 && seg[0] == "api" && seg[1] == "v1" && seg[2] == "namespaces" && seg[4] == "serviceaccounts" && len(seg) <= 6:
		coll = "/" + strings.Join(seg[:5], "/")
		if len(seg) == 6 {
			name = seg[5]
		}
		return coll, name, true
	case len(seg) >= 6 && seg[0] == "apis" && seg[1] == "rbac.authorization.k8s.io" && seg[3] == "namespaces" && (seg[5] == "roles" || seg[5] == "rolebindings") && len(seg) <= 7:
		coll = "/" + strings.Join(seg[:6], "/")
		if len(seg) == 7 {
			name = seg[6]
		}
		return coll, name, true
	case len(seg) >= 4 && seg[0] == "apis" && seg[1] == "rbac.authorization.k8s.io" && seg[3] == "clusterroles" && len(seg) <= 5:
		coll = "/" + strings.Join(seg[:4], "/")
		if len(seg) == 5 {
			name = seg[4]
		}
		return coll, name, true
	}
	return "", "", false
}

func plural(coll string) string { return coll[strings.LastIndex(coll, "/")+1:] }

func kindOf(coll string) string {
	switch plural(coll) {
	case "serviceaccounts":
		return "ServiceAccount"
	case "roles":
		return "Role"
	case "rolebindings":
		return "RoleBinding"
	case "clusterroles":
		return "ClusterRole"
	}
	return "Object"
}

func readObj(r *http.Request) (map[string]any, error) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, err
	}
	var obj map[string]any
	if err := json.Unmarshal(body, &obj); err != nil {
		return nil, err
	}
	return obj, nil
}

func matchLabels(o map[string]any, sel string) bool {
	if sel == "" {
		return true
	}
	md, _ := o["metadata"].(map[string]any)
	lb, _ := md["labels"].(map[string]any)
	for _, part := range strings.Split(sel, ",") {
		kv := strings.SplitN(part, "=", 2)
		if len(kv) != 2 || fmt.Sprint(lb[kv[0]]) != kv[1] {
			return false
		}
	}
	return true
}

// Put stores an object directly (tests seed pre-existing resources).
func (k *Kube) Put(coll, name string, obj map[string]any) { k.put(coll, name, obj) }

// review answers a SelfSubjectAccessReview like the API server: the object
// must say so (apiVersion, kind), carry exactly one of resourceAttributes
// and nonResourceAttributes, and a resource attribute needs a verb. A
// resource in the wrong API group is simply not allowed.
func (k *Kube) review(w http.ResponseWriter, r *http.Request) {
	var req struct {
		APIVersion string `json:"apiVersion"`
		Kind       string `json:"kind"`
		Spec       struct {
			ResourceAttributes *struct {
				Namespace string `json:"namespace"`
				Verb      string `json:"verb"`
				Group     string `json:"group"`
				Resource  string `json:"resource"`
			} `json:"resourceAttributes"`
			NonResourceAttributes map[string]any `json:"nonResourceAttributes"`
		} `json:"spec"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		kerr(w, 400, "BadRequest", err.Error())
		return
	}
	if req.Kind != "SelfSubjectAccessReview" || req.APIVersion != "authorization.k8s.io/v1" {
		kerr(w, 400, "BadRequest", "the body must be an authorization.k8s.io/v1 SelfSubjectAccessReview")
		return
	}
	ra := req.Spec.ResourceAttributes
	if (ra == nil) == (req.Spec.NonResourceAttributes == nil) {
		kerr(w, 422, "Invalid", "spec: Invalid value: exactly one of nonResourceAttributes or resourceAttributes must be specified")
		return
	}
	allowed := true
	if ra != nil {
		if ra.Verb == "" || ra.Resource == "" {
			kerr(w, 422, "Invalid", "spec.resourceAttributes: verb and resource are required")
			return
		}
		group := map[string]string{"serviceaccounts": "", "roles": "rbac.authorization.k8s.io", "rolebindings": "rbac.authorization.k8s.io", "clusterroles": "rbac.authorization.k8s.io"}
		if g, known := group[ra.Resource]; known && g != ra.Group {
			allowed = false
		}
		if k.ScopedTo != "" && ra.Namespace != k.ScopedTo {
			allowed = false
		}
		k.Reviews = append(k.Reviews, ra.Verb+" "+ra.Group+"/"+ra.Resource+"@"+ra.Namespace)
		for _, d := range k.DenyReview {
			if d == ra.Verb+" "+ra.Resource {
				allowed = false
			}
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(201)
	_ = json.NewEncoder(w).Encode(map[string]any{"apiVersion": "authorization.k8s.io/v1", "kind": "SelfSubjectAccessReview", "status": map[string]any{"allowed": allowed}})
}
