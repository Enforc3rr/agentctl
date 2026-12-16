package fakes

import (
	"encoding/xml"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// STS fakes the AWS STS calls agentctl makes for credentials (AssumeRole and
// GetCallerIdentity, the latter also for the operator's own key, which is how
// a local profile's account is found). It is strict: requests must be signed by
// a known access key (the operator's AdminKey for AssumeRole, an issued
// session key plus its token for GetCallerIdentity), the role must be
// registered with AddRole, and the duration must be 900 to 43200 seconds.
// Point modules.aws.endpoint at it.
type STS struct {
	mu       sync.Mutex
	AdminKey string // the operator's access key id
	Account  string
	Now      func() time.Time
	roles    map[string]bool
	sessions map[string]stsSession // access key id -> session
	seq      int
	// Calls counts AssumeRole calls per role ARN.
	Calls map[string]int
	// Durations records the DurationSeconds of every AssumeRole call.
	Durations []int
}
type OrgAccount struct{ ID, Name, Status string }

type stsSession struct {
	token, arn string
	expires    time.Time
}

// NewSTS returns a fake for account 123456789012 that accepts adminKey as the
// operator's access key.
func NewSTS(adminKey string) *STS {
	return &STS{AdminKey: adminKey, Account: "123456789012", Now: time.Now, roles: map[string]bool{}, sessions: map[string]stsSession{}, Calls: map[string]int{}}
}

// AddRole makes arn assumable.
func (s *STS) AddRole(arn string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.roles[arn] = true
}

// RemoveRole makes arn unassumable (the role was deleted).
func (s *STS) RemoveRole(arn string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.roles, arn)
}

var credKeyRE = regexp.MustCompile(`Credential=([A-Za-z0-9]+)/`)

func stsErr(w http.ResponseWriter, code int, kind, msg string) {
	w.Header().Set("Content-Type", "text/xml")
	w.WriteHeader(code)
	fmt.Fprintf(w, `<ErrorResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><Error><Type>Sender</Type><Code>%s</Code><Message>%s</Message></Error><RequestId>fake</RequestId></ErrorResponse>`, kind, xmlEsc(msg))
}

func xmlEsc(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

// ServeHTTP implements http.Handler.
func (s *STS) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.Method != http.MethodPost || r.URL.Path != "/" {
		stsErr(w, 400, "InvalidAction", "STS fake: POST / only")
		return
	}
	if err := r.ParseForm(); err != nil {
		stsErr(w, 400, "MalformedQueryString", err.Error())
		return
	}
	if r.PostForm.Get("Version") != "2011-06-15" {
		stsErr(w, 400, "InvalidAction", "bad Version")
		return
	}
	m := credKeyRE.FindStringSubmatch(r.Header.Get("Authorization"))
	if len(m) != 2 {
		stsErr(w, 403, "MissingAuthenticationToken", "request is not signed")
		return
	}
	key := m[1]
	now := s.Now()
	switch r.PostForm.Get("Action") {
	case "AssumeRole":
		if key != s.AdminKey {
			stsErr(w, 403, "InvalidClientTokenId", "the security token included in the request is invalid")
			return
		}
		arn, name := r.PostForm.Get("RoleArn"), r.PostForm.Get("RoleSessionName")
		if !s.roles[arn] {
			stsErr(w, 403, "AccessDenied", "not authorized to perform sts:AssumeRole on "+arn)
			return
		}
		if name == "" || len(name) > 64 {
			stsErr(w, 400, "ValidationError", "bad RoleSessionName")
			return
		}
		dur := 3600
		if d := r.PostForm.Get("DurationSeconds"); d != "" {
			n, err := strconv.Atoi(d)
			if err != nil || n < 900 || n > 43200 {
				stsErr(w, 400, "ValidationError", "DurationSeconds must be 900 to 43200")
				return
			}
			dur = n
		}
		s.seq++
		s.Calls[arn]++
		s.Durations = append(s.Durations, dur)
		id := fmt.Sprintf("ASIAFAKE%08d", s.seq)
		sess := stsSession{token: fmt.Sprintf("FakeSessionToken%08d", s.seq), arn: strings.Replace(strings.Replace(arn, ":role/", ":assumed-role/", 1), "arn:aws:iam", "arn:aws:sts", 1) + "/" + name, expires: now.Add(time.Duration(dur) * time.Second)}
		s.sessions[id] = sess
		w.Header().Set("Content-Type", "text/xml")
		fmt.Fprintf(w, `<AssumeRoleResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><AssumeRoleResult><Credentials><AccessKeyId>%s</AccessKeyId><SecretAccessKey>fakesecret%08d</SecretAccessKey><SessionToken>%s</SessionToken><Expiration>%s</Expiration></Credentials><AssumedRoleUser><AssumedRoleId>AROAFAKE:%s</AssumedRoleId><Arn>%s</Arn></AssumedRoleUser></AssumeRoleResult><ResponseMetadata><RequestId>fake</RequestId></ResponseMetadata></AssumeRoleResponse>`,
			id, s.seq, sess.token, sess.expires.UTC().Format("2006-01-02T15:04:05Z"), xmlEsc(name), xmlEsc(sess.arn))
	case "GetCallerIdentity":
		if key == s.AdminKey { // the operator's own credentials
			w.Header().Set("Content-Type", "text/xml")
			fmt.Fprintf(w, `<GetCallerIdentityResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><GetCallerIdentityResult><Arn>arn:aws:iam::%s:user/operator</Arn><UserId>AIDAFAKE</UserId><Account>%s</Account></GetCallerIdentityResult><ResponseMetadata><RequestId>fake</RequestId></ResponseMetadata></GetCallerIdentityResponse>`, s.Account, s.Account)
			return
		}
		sess, ok := s.sessions[key]
		if !ok || r.Header.Get("X-Amz-Security-Token") != sess.token {
			stsErr(w, 403, "InvalidClientTokenId", "the security token included in the request is invalid")
			return
		}
		if !now.Before(sess.expires) {
			stsErr(w, 403, "ExpiredToken", "the security token included in the request is expired")
			return
		}
		w.Header().Set("Content-Type", "text/xml")
		fmt.Fprintf(w, `<GetCallerIdentityResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><GetCallerIdentityResult><Arn>%s</Arn><UserId>AROAFAKE</UserId><Account>%s</Account></GetCallerIdentityResult><ResponseMetadata><RequestId>fake</RequestId></ResponseMetadata></GetCallerIdentityResponse>`, xmlEsc(sess.arn), s.Account)
	default:
		stsErr(w, 400, "InvalidAction", "STS fake does not implement "+r.PostForm.Get("Action"))
	}
}
