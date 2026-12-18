package fakes

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// GitHub fakes the parts of the GitHub REST API used by the github module:
// App installations, installation access tokens, and GET /user for PATs.
type GitHub struct {
	mu            sync.Mutex
	AppID         string
	Key           *rsa.PrivateKey
	Installations map[string]*GitHubInstallation // id -> installation
	PATs          map[string]string              // token -> login
	Orgs          map[string]bool                // organisations GET /orgs/NAME finds
	// Memberships maps a PAT login to org -> membership state ("active", "pending").
	Memberships map[string]map[string]string
	Issued      []IssuedToken
	seq         int
}

// GitHubInstallation is one App installation.
type GitHubInstallation struct {
	ID    string
	Owner string
	User  bool // the owner is a user, not an organisation
	Repos []string
}

// IssuedToken records a minted installation token.
type IssuedToken struct {
	Token        string
	Installation string
	Repositories []string
	Permissions  map[string]string
}

// NewGitHub returns a fake App (id 12345) installed on "acme" (installation 1)
// with repos api, web and infra, and one valid PAT "ghp_fakebot" for user "bot".
func NewGitHub() (*GitHub, error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, err
	}
	return &GitHub{
		AppID: "12345",
		Key:   key,
		Installations: map[string]*GitHubInstallation{
			"1": {ID: "1", Owner: "acme", Repos: []string{"api", "web", "infra"}},
		},
		PATs:        map[string]string{"ghp_fakebot": "bot"},
		Orgs:        map[string]bool{"acme": true},
		Memberships: map[string]map[string]string{"bot": {"acme": "active"}},
	}, nil
}

// KeyPEM returns the App private key as PKCS#1 PEM.
func (g *GitHub) KeyPEM() []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(g.Key)})
}

func ghErr(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]any{"message": msg, "documentation_url": "https://docs.github.com/rest"})
}

// verifyJWT checks an App JWT's signature, issuer and expiry.
func (g *GitHub) verifyJWT(tok string) error {
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		return fmt.Errorf("A JSON web token could not be decoded")
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return err
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(&g.Key.PublicKey, crypto.SHA256, sum[:], sig); err != nil {
		return fmt.Errorf("JWT signature does not match the App's public key")
	}
	var hdr struct {
		Alg string `json:"alg"`
	}
	hb, _ := base64.RawURLEncoding.DecodeString(parts[0])
	_ = json.Unmarshal(hb, &hdr)
	if hdr.Alg != "RS256" {
		return fmt.Errorf("JWT alg must be RS256")
	}
	cb, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return err
	}
	var c struct {
		Iat int64 `json:"iat"`
		Exp int64 `json:"exp"`
		Iss any   `json:"iss"`
	}
	if err := json.Unmarshal(cb, &c); err != nil {
		return err
	}
	if fmt.Sprint(c.Iss) != g.AppID {
		return fmt.Errorf("JWT iss %v is not app %s", c.Iss, g.AppID)
	}
	now := time.Now().Unix()
	if c.Exp < now || c.Iat > now+60 || c.Exp-c.Iat > 600 {
		return fmt.Errorf("'Expiration time' claim ('exp') is too far in the future or expired")
	}
	return nil
}

func (g *GitHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if bearer == "" {
		ghErr(w, 401, "Requires authentication")
		return
	}
	seg := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	switch {
	case r.Method == "GET" && r.URL.Path == "/user":
		login, ok := g.PATs[bearer]
		if !ok {
			ghErr(w, 401, "Bad credentials")
			return
		}
		w.Header().Set("X-OAuth-Scopes", "repo, read:org")
		writeJSON(w, map[string]any{"login": login, "id": 42})
	case r.Method == "GET" && r.URL.Path == "/app":
		if err := g.verifyJWT(bearer); err != nil {
			ghErr(w, 401, err.Error())
			return
		}
		writeJSON(w, map[string]any{"id": atoi(g.AppID), "slug": "agentctl-fake"})
	case r.Method == "GET" && len(seg) == 3 && (seg[0] == "orgs" || seg[0] == "users") && seg[2] == "installation":
		if err := g.verifyJWT(bearer); err != nil {
			ghErr(w, 401, err.Error())
			return
		}
		for _, in := range g.Installations {
			if strings.EqualFold(in.Owner, seg[1]) {
				writeJSON(w, map[string]any{"id": atoi(in.ID), "account": map[string]any{"login": in.Owner}})
				return
			}
		}
		ghErr(w, 404, "Not Found")
	case r.Method == "GET" && len(seg) == 3 && seg[0] == "app" && seg[1] == "installations":
		if err := g.verifyJWT(bearer); err != nil {
			ghErr(w, 401, err.Error())
			return
		}
		in, ok := g.Installations[seg[2]]
		if !ok {
			ghErr(w, 404, "Not Found")
			return
		}
		typ := "Organization"
		if in.User {
			typ = "User"
		}
		writeJSON(w, map[string]any{"id": atoi(in.ID), "account": map[string]any{"login": in.Owner, "type": typ}, "app_id": atoi(g.AppID), "repository_selection": "selected"})
	// GET /user/memberships/orgs/NAME: the authenticated user's membership.
	case r.Method == "GET" && len(seg) == 4 && seg[0] == "user" && seg[1] == "memberships" && seg[2] == "orgs":
		login, ok := g.PATs[bearer]
		if !ok {
			ghErr(w, 401, "Bad credentials")
			return
		}
		for o, st := range g.Memberships[login] {
			if strings.EqualFold(o, seg[3]) {
				writeJSON(w, map[string]any{"state": st, "role": "member", "organization": map[string]any{"login": o}})
				return
			}
		}
		ghErr(w, 404, "Not Found")
	// GET /orgs/NAME: needs a valid user token (a JWT is not one).
	case r.Method == "GET" && len(seg) == 2 && seg[0] == "orgs":
		if _, ok := g.PATs[bearer]; !ok {
			ghErr(w, 401, "Bad credentials")
			return
		}
		for o := range g.Orgs {
			if strings.EqualFold(o, seg[1]) {
				writeJSON(w, map[string]any{"login": o, "type": "Organization"})
				return
			}
		}
		ghErr(w, 404, "Not Found")
	case r.Method == "POST" && len(seg) == 4 && seg[0] == "app" && seg[1] == "installations" && seg[3] == "access_tokens":
		if err := g.verifyJWT(bearer); err != nil {
			ghErr(w, 401, err.Error())
			return
		}
		in, ok := g.Installations[seg[2]]
		if !ok {
			ghErr(w, 404, "Not Found")
			return
		}
		body, _ := io.ReadAll(r.Body)
		var req struct {
			Repositories []string          `json:"repositories"`
			Permissions  map[string]string `json:"permissions"`
		}
		if err := json.Unmarshal(body, &req); err != nil {
			ghErr(w, 400, "Problems parsing JSON")
			return
		}
		for _, rp := range req.Repositories {
			if !containsStr(in.Repos, rp) {
				ghErr(w, 422, "There is at least one repository that does not exist or is not accessible to the parent installation.")
				return
			}
		}
		g.seq++
		tok := fmt.Sprintf("ghs_fake%04d", g.seq)
		g.Issued = append(g.Issued, IssuedToken{Token: tok, Installation: in.ID, Repositories: req.Repositories, Permissions: req.Permissions})
		repos := []map[string]any{}
		names := req.Repositories
		if len(names) == 0 {
			names = in.Repos
		}
		for _, n := range names {
			repos = append(repos, map[string]any{"name": n, "full_name": in.Owner + "/" + n})
		}
		w.WriteHeader(201)
		writeJSON(w, map[string]any{"token": tok, "expires_at": time.Now().Add(time.Hour).UTC().Format(time.RFC3339), "permissions": req.Permissions, "repositories": repos})
	default:
		ghErr(w, 404, "Not Found")
	}
}

func containsStr(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

func atoi(s string) int64 {
	var n int64
	fmt.Sscan(s, &n)
	return n
}
