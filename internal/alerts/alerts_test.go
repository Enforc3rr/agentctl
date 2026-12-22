package alerts

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Enforc3rr/agentctl/internal/model"
)

var t0 = time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)

func TestDecide(t *testing.T) {
	const six = 6 * time.Hour
	type step struct {
		at    time.Duration
		class string
		want  Action
	}
	cases := []struct {
		name   string
		remind time.Duration
		steps  []step
	}{
		{"ok stays quiet", six, []step{{0, "ok", ActNone}, {time.Hour, "ok", ActNone}, {10 * time.Hour, "ok", ActNone}}},
		{"first alert sends, a monitor run every 5 minutes does not repeat", six, []step{
			{0, "alert", ActChange}, {5 * time.Minute, "alert", ActNone}, {10 * time.Minute, "alert", ActNone}, {5 * time.Hour, "alert", ActNone},
			{6 * time.Hour, "alert", ActRemind}, {6*time.Hour + 5*time.Minute, "alert", ActNone}, {12 * time.Hour, "alert", ActRemind},
		}},
		{"recovery is sent once", six, []step{{0, "warning", ActChange}, {5 * time.Minute, "ok", ActRecover}, {10 * time.Minute, "ok", ActNone}}},
		{"first run ok after nothing is silent", six, []step{{0, "ok", ActNone}, {5 * time.Minute, "warning", ActChange}}},
		{"a step between warning and alert is a change", six, []step{{0, "warning", ActChange}, {5 * time.Minute, "alert", ActChange}, {10 * time.Minute, "warning", ActChange}}},
		{"flapping sends every change", six, []step{{0, "alert", ActChange}, {time.Minute, "ok", ActRecover}, {2 * time.Minute, "alert", ActChange}}},
		{"reminders off", 0, []step{{0, "alert", ActChange}, {48 * time.Hour, "alert", ActNone}}},
		{"the reminder clock restarts at a change", six, []step{{0, "warning", ActChange}, {5 * time.Hour, "alert", ActChange}, {10 * time.Hour, "alert", ActNone}, {11 * time.Hour, "alert", ActRemind}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var tr Track
			for i, s := range tc.steps {
				var act Action
				act, tr = Decide(tr, s.class, t0.Add(s.at), tc.remind)
				if act != s.want {
					t.Fatalf("step %d (%s at %s): %q, want %q", i, s.class, s.at, act, s.want)
				}
			}
		})
	}
}

func TestDecideClockSetBackRemindsRatherThanStaysSilent(t *testing.T) {
	_, tr := Decide(Track{}, "alert", t0, time.Hour)
	if act, _ := Decide(tr, "alert", t0.Add(-5*time.Hour), time.Hour); act != ActRemind {
		t.Fatalf("act = %q", act)
	}
}

func TestThrottle(t *testing.T) {
	var th Throttle
	var v Verdict
	for i := 0; i < MaxPerHour; i++ {
		if v, th = th.Allow(t0.Add(time.Duration(i)*time.Second), false); v != Send {
			t.Fatalf("event %d: %v", i, v)
		}
	}
	if v, th = th.Allow(t0.Add(time.Minute), false); v != Notice {
		t.Fatalf("11th event: %v, want the one muted notice", v)
	}
	for i := 0; i < 50; i++ {
		if v, th = th.Allow(t0.Add(time.Minute+time.Duration(i)*time.Second), false); v != Drop {
			t.Fatalf("event after the notice: %v", v)
		}
	}
	// the window slides: an hour later, sending resumes
	if v, th = th.Allow(t0.Add(61*time.Minute), false); v != Send {
		t.Fatalf("after the hour: %v", v)
	}
	if len(th.Window) > MaxPerHour {
		t.Fatalf("window grew to %d", len(th.Window))
	}
}

// A step into alert may use a small reserve beyond the hourly limit, and only that.
func TestThrottleReserveIsBounded(t *testing.T) {
	var th Throttle
	var v Verdict
	for i := 0; i < MaxPerHour; i++ {
		v, th = th.Allow(t0.Add(time.Duration(i)*time.Second), false)
	}
	if v, th = th.Allow(t0.Add(time.Minute), false); v != Notice {
		t.Fatalf("an ordinary message over the limit: %v", v)
	}
	for i := 0; i < Reserve; i++ {
		if v, th = th.Allow(t0.Add(2*time.Minute+time.Duration(i)*time.Second), true); v != Send {
			t.Fatalf("priority %d: %v", i, v)
		}
	}
	if v, _ = th.Allow(t0.Add(3*time.Minute), true); v == Send {
		t.Fatal("the reserve is not bounded")
	}
	if got, want := th.Resume(t0.Add(3*time.Minute)), t0.Add(3*time.Second+Per); !got.Equal(want) {
		t.Fatalf("resume at %v, want %v", got, want)
	}
}

func TestThrottleForgetsFutureEntries(t *testing.T) {
	th := Throttle{}
	for i := 0; i < MaxPerHour; i++ {
		th.Window = append(th.Window, t0.Add(24*time.Hour)) // a clock that was set far forward
	}
	if v, _ := th.Allow(t0, false); v != Send {
		t.Fatalf("verdict %v: entries from the future must not mute for good", v)
	}
}

func TestCleanStripsAndCuts(t *testing.T) {
	in := "line one\nline\ttwo\x1b[31m red \x00 \u202eevil\u202c \u200b zero\u2028sep"
	got := Clean(in, 500)
	for _, r := range got {
		if r < 0x20 || r == 0x7f || (r >= 0x202a && r <= 0x202e) || r == 0x200b || r == 0x2028 {
			t.Fatalf("control or invisible rune %U left in %q", r, got)
		}
	}
	if !strings.HasPrefix(got, "line one line two") {
		t.Fatalf("got %q", got)
	}
	long := strings.Repeat("é", 800)
	if g := Clean(long, MaxBody); len([]rune(g)) != MaxBody+1 || !strings.HasSuffix(g, "…") {
		t.Fatalf("not cut at 500 characters: %d", len([]rune(g)))
	}
}

const hostile = "@everyone @here <!channel> <!here|here> <@U123ABC> <#C123> <@&99> <https://evil.example/x|click here> [click](https://evil.example) https://evil.example/path www.evil.example *bold* `code` ~strike~ ||spoiler|| > quote\n# heading"

func TestSlackPayloadEscapesMarkupAndMentions(t *testing.T) {
	ev := Event{Agent: "vm-monitor", Level: "alert", Act: ActChange, Time: t0, Body: hostile}
	raw, err := ev.Payload(model.WebhookSlack)
	if err != nil {
		t.Fatal(err)
	}
	var p map[string]any
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	text := p["text"].(string)
	for _, bad := range []string{"<!channel>", "<!here", "<@U123ABC>", "<#C123>", "<@&99>", "<https", "@everyone", "@here", "://", "www.evil"} {
		if strings.Contains(text, bad) {
			t.Errorf("slack text still has %q:\n%s", bad, text)
		}
	}
	if strings.Contains(text, "<") && !strings.Contains(text, "&lt;") {
		t.Error("angle brackets not escaped")
	}
	if strings.ContainsAny(strings.ReplaceAll(text, "&lt;", ""), "<>") {
		t.Errorf("raw angle brackets in %q", text)
	}
	if p["mrkdwn"] != false || p["link_names"] != float64(0) {
		t.Errorf("markup flags: %v", p)
	}
}

func TestDiscordPayloadEscapesMarkupAndMentions(t *testing.T) {
	ev := Event{Agent: "vm-monitor", Level: "alert", Act: ActChange, Time: t0, Body: hostile}
	raw, _ := ev.Payload(model.WebhookDiscord)
	var p struct {
		Content string `json:"content"`
		Allowed struct {
			Parse []string `json:"parse"`
		} `json:"allowed_mentions"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	if p.Allowed.Parse == nil || len(p.Allowed.Parse) != 0 {
		t.Fatalf("allowed_mentions.parse must be an empty list: %s", raw)
	}
	for _, bad := range []string{"@everyone", "@here", "://", "www.evil"} {
		if strings.Contains(p.Content, bad) {
			t.Errorf("discord content still has %q", bad)
		}
	}
	for _, ch := range []string{"<", "*", "`", "~", "|", ">", "#", "["} {
		for i := strings.Index(p.Content, ch); i >= 0; {
			if i == 0 || p.Content[i-1] != '\\' {
				// the only unescaped ones may be inside our own title; the hostile text is after the first newline
				if i > strings.Index(p.Content, "\n") {
					t.Errorf("unescaped %q at %d in %q", ch, i, p.Content)
				}
			}
			j := strings.Index(p.Content[i+1:], ch)
			if j < 0 {
				break
			}
			i += 1 + j
		}
	}
	if len([]rune(p.Content)) > 2000 {
		t.Fatal("over the Discord limit")
	}
}

func TestGenericPayloadIsJSONWithCleanText(t *testing.T) {
	ev := Event{Agent: "vm-monitor", Level: "weird<>", Act: ActChange, Time: t0, Body: "a\x00b\nc"}
	raw, _ := ev.Payload(model.WebhookGeneric)
	var p map[string]string
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	if p["level"] != "unknown" || p["source"] != "agentctl" || strings.ContainsAny(p["text"], "\x00") || !strings.Contains(p["text"], "ab c") {
		t.Fatalf("payload %v", p)
	}
}

func TestMessageTexts(t *testing.T) {
	cases := []struct {
		ev   Event
		want string
	}{
		{Event{Agent: "m", Level: "alert", Act: ActChange, Time: t0, Body: "web-2 is down"}, "agentctl: m reports alert (10:00 UTC 2026-12-22)\nweb-2 is down"},
		{Event{Agent: "m", Level: "failed", Act: ActChange, Time: t0}, "agentctl: m reports failed (10:00 UTC 2026-12-22)"},
		{Event{Agent: "m", Level: "alert", Act: ActRemind, Time: t0.Add(6 * time.Hour), Since: t0}, "agentctl: m is still alert, since 10:00 UTC (reminder, 16:00 UTC 2026-12-22)"},
		{Event{Agent: "m", Level: "ok", Act: ActRecover, Time: t0}, "agentctl: m is back to ok (10:00 UTC 2026-12-22)"},
		{Event{Agent: "m", Subject: "cloud access renewal", Act: ActChange, Time: t0, Body: "gcp role r: sign-in expired"}, "agentctl: m cloud access renewal failing (10:00 UTC 2026-12-22)\ngcp role r: sign-in expired"},
		{Event{Notice: "agentctl: m sent too many alerts"}, "agentctl: m sent too many alerts"},
	}
	for _, c := range cases {
		if got := c.ev.Text(); got != c.want {
			t.Errorf("got  %q\nwant %q", got, c.want)
		}
	}
	if !strings.HasPrefix((Event{Agent: "m", Level: "alert", Time: t0}).ChatText(), "[alert] ") {
		t.Fatal("chat text is not marked")
	}
}

func TestBlockedAddr(t *testing.T) {
	for _, s := range []string{"127.0.0.1", "10.1.2.3", "172.16.0.1", "192.168.1.1", "169.254.169.254", "100.64.0.1", "0.0.0.0", "::1", "fe80::1", "fd00:ec2::254", "::ffff:10.0.0.1", "::ffff:169.254.169.254", "64:ff9b::a00:1", "2002:a00:1::1", "224.0.0.1", "255.255.255.255", "::10.0.0.1", "2001:0:4136:e378:8000:63bf:3fff:fdd2", "64:ff9b:1::808:808", "64:ff9b:1::a00:1"} {
		if !BlockedAddr(netip.MustParseAddr(s)) {
			t.Errorf("%s should be blocked", s)
		}
	}
	for _, s := range []string{"8.8.8.8", "1.1.1.1", "2606:4700:4700::1111", "::ffff:8.8.8.8"} {
		if BlockedAddr(netip.MustParseAddr(s)) {
			t.Errorf("%s should be allowed", s)
		}
	}
}

func TestValidateURL(t *testing.T) {
	ok := []struct {
		u  string
		ap bool
	}{{"https://hooks.slack.com/services/T/B/x", false}, {"http://127.0.0.1:8080/x", true}, {"http://localhost/x", true}}
	for _, c := range ok {
		if err := ValidateURL(c.u, c.ap); err != nil {
			t.Errorf("%s: %v", c.u, err)
		}
	}
	bad := []struct {
		u  string
		ap bool
	}{{"", false}, {"http://hooks.example.com/x", false}, {"http://127.0.0.1/x", false}, {"http://10.0.0.1/x", true}, {"ftp://x/y", false}, {"https://user:pw@x.example/y", false}, {"https:///nohost", false}, {"https://x.example/a b", false}, {"not a url", false}, {"https://x.example/" + strings.Repeat("a", 3000), false}}
	for _, c := range bad {
		err := ValidateURL(c.u, c.ap)
		if err == nil {
			t.Errorf("%q accepted", c.u)
			continue
		}
		if c.u != "" && strings.Contains(err.Error(), c.u) {
			t.Errorf("error echoes the URL: %v", err)
		}
	}
}

// ---------- delivery ----------

type tlsFix struct {
	srv  *httptest.Server
	cfg  *tls.Config
	sndr *Sender
	slp  *sleeps
}

type sleeps struct {
	mu sync.Mutex
	d  []time.Duration
}

func (s *sleeps) Sleep(_ context.Context, d time.Duration) {
	s.mu.Lock()
	s.d = append(s.d, d)
	s.mu.Unlock()
}
func (s *sleeps) get() []time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]time.Duration(nil), s.d...)
}

func newTLSFix(t *testing.T, h http.HandlerFunc) *tlsFix {
	t.Helper()
	srv := httptest.NewTLSServer(h)
	t.Cleanup(srv.Close)
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	f := &tlsFix{srv: srv, cfg: &tls.Config{RootCAs: pool}, slp: &sleeps{}}
	f.sndr = &Sender{TLS: f.cfg, Sleep: f.slp.Sleep}
	return f
}

func (f *tlsFix) target() Target {
	return Target{URL: f.srv.URL + "/hook/SECRET-TOKEN-123", AllowPrivate: true}
}

func TestSendDelivers(t *testing.T) {
	var got struct {
		path, ct, ua, body string
	}
	f := newTLSFix(t, func(w http.ResponseWriter, r *http.Request) {
		b := make([]byte, 1000)
		n, _ := r.Body.Read(b)
		got.path, got.ct, got.ua, got.body = r.URL.Path, r.Header.Get("Content-Type"), r.UserAgent(), string(b[:n])
		w.WriteHeader(200)
	})
	if err := f.sndr.Send(context.Background(), f.target(), []byte(`{"text":"hi"}`)); err != nil {
		t.Fatal(err)
	}
	if got.path != "/hook/SECRET-TOKEN-123" || got.ct != "application/json" || got.body != `{"text":"hi"}` {
		t.Fatalf("%+v", got)
	}
}

func TestSendRefusesRedirects(t *testing.T) {
	var hits atomic.Int32
	f := newTLSFix(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path == "/hook/SECRET-TOKEN-123" {
			http.Redirect(w, r, "/elsewhere", http.StatusFound)
			return
		}
		t.Error("the redirect was followed")
	})
	err := f.sndr.Send(context.Background(), f.target(), []byte(`{}`))
	if err == nil || !Refused(err) || hits.Load() != 1 {
		t.Fatalf("err %v, hits %d: a redirect must fail at once without being followed", err, hits.Load())
	}
	if strings.Contains(err.Error(), "SECRET-TOKEN") || strings.Contains(err.Error(), f.srv.Listener.Addr().String()) {
		t.Fatalf("error carries the URL: %v", err)
	}
}

func TestSendRetriesAndHonoursRetryAfter(t *testing.T) {
	var n atomic.Int32
	f := newTLSFix(t, func(w http.ResponseWriter, r *http.Request) {
		switch n.Add(1) {
		case 1:
			w.Header().Set("Retry-After", "7")
			w.WriteHeader(429)
		case 2:
			w.WriteHeader(502)
		default:
			w.WriteHeader(200)
		}
	})
	if err := f.sndr.Send(context.Background(), f.target(), []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	if n.Load() != 3 {
		t.Fatalf("%d tries", n.Load())
	}
	if d := f.slp.get(); len(d) != 2 || d[0] != 7*time.Second || d[1] != 2*time.Second {
		t.Fatalf("pauses %v, want the 7 s the server asked for and then 2 s", d)
	}
}

func TestSendGivesUpAfterThreeTries(t *testing.T) {
	var n atomic.Int32
	f := newTLSFix(t, func(w http.ResponseWriter, r *http.Request) { n.Add(1); w.WriteHeader(500) })
	err := f.sndr.Send(context.Background(), f.target(), []byte(`{}`))
	var de *DeliveryError
	if err == nil || n.Load() != 3 || !asDE(err, &de) || de.Status != 500 {
		t.Fatalf("err %v after %d tries", err, n.Load())
	}
}

func asDE(err error, de **DeliveryError) bool { d, ok := err.(*DeliveryError); *de = d; return ok }

func TestSendDoesNotRetryAClientError(t *testing.T) {
	var n atomic.Int32
	f := newTLSFix(t, func(w http.ResponseWriter, r *http.Request) { n.Add(1); w.WriteHeader(404) })
	if err := f.sndr.Send(context.Background(), f.target(), []byte(`{}`)); err == nil || n.Load() != 1 {
		t.Fatalf("err %v after %d tries", err, n.Load())
	}
}

func TestSendRefusesPrivateAddressesAtDialTime(t *testing.T) {
	var dials atomic.Int32
	dial := func(context.Context, string, string) (net.Conn, error) { dials.Add(1); return nil, net.ErrClosed }
	resolves := map[string][]netip.Addr{
		"metadata.example": {netip.MustParseAddr("169.254.169.254")},
		"internal.example": {netip.MustParseAddr("10.0.0.5")},
		"mixed.example":    {netip.MustParseAddr("127.0.0.1")},
		"rebind.example":   {netip.MustParseAddr("192.168.0.1"), netip.MustParseAddr("fd00::1")},
	}
	s := &Sender{Resolve: func(_ context.Context, h string) ([]netip.Addr, error) { return resolves[h], nil }, Dial: dial, Sleep: func(context.Context, time.Duration) {}}
	for _, u := range []string{
		"https://metadata.example/latest/meta-data", "https://internal.example/hook", "https://mixed.example/x", "https://rebind.example/x",
		"https://127.0.0.1/x", "https://[::1]/x", "https://169.254.169.254/x", "https://[::ffff:10.0.0.1]/x",
	} {
		err := s.Send(context.Background(), Target{URL: u}, []byte(`{}`))
		if err == nil || !Refused(err) {
			t.Errorf("%s: err %v, want a refusal", u, err)
		}
		if err != nil && (strings.Contains(err.Error(), u) || strings.Contains(err.Error(), "metadata.example")) {
			t.Errorf("error echoes the URL: %v", err)
		}
	}
	if dials.Load() != 0 {
		t.Fatalf("%d connections were attempted to blocked addresses", dials.Load())
	}
}

func TestSendAllowPrivateIsPerWebhook(t *testing.T) {
	f := newTLSFix(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) })
	tg := f.target()
	tg.AllowPrivate = false
	if err := f.sndr.Send(context.Background(), tg, []byte(`{}`)); err == nil || !Refused(err) {
		t.Fatalf("loopback was reached without the allowance: %v", err)
	}
}

func TestSendNeverUsesAProxy(t *testing.T) {
	var proxied atomic.Int32
	p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { proxied.Add(1) }))
	defer p.Close()
	t.Setenv("HTTPS_PROXY", p.URL)
	t.Setenv("HTTP_PROXY", p.URL)
	f := newTLSFix(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) })
	if err := f.sndr.Send(context.Background(), f.target(), []byte(`{}`)); err != nil || proxied.Load() != 0 {
		t.Fatalf("err %v, proxied %d", err, proxied.Load())
	}
}

func TestSendTimeoutErrorHasNoURL(t *testing.T) {
	// an unroutable-but-allowed address: the dial hook fails as a timeout would
	s := &Sender{Dial: func(context.Context, string, string) (net.Conn, error) { return nil, &net.DNSError{IsTimeout: true} }, Sleep: func(context.Context, time.Duration) {}}
	err := s.Send(context.Background(), Target{URL: "https://203.0.113.9:8443/hook/SECRET-TOKEN-123", AllowPrivate: true}, []byte(`{}`))
	if err == nil {
		t.Fatal("no error")
	}
	if strings.Contains(err.Error(), "SECRET") || strings.Contains(err.Error(), "203.0.113.9") {
		t.Fatalf("error carries the URL: %v", err)
	}
}

func TestSendCertificateRejected(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) }))
	defer srv.Close()
	s := &Sender{Sleep: func(context.Context, time.Duration) {}} // the system roots do not know the test CA
	err := s.Send(context.Background(), Target{URL: srv.URL + "/SECRET-PATH", AllowPrivate: true}, []byte(`{}`))
	if err == nil || strings.Contains(err.Error(), "SECRET-PATH") {
		t.Fatalf("err %v", err)
	}
}
