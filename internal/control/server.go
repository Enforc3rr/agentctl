package control

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"time"
)

const (
	// MaxLine is the longest request line the server accepts.
	MaxLine     = 64 << 10
	readTimeout = 10 * time.Second // default deadline once a connection has sent a valid request
	preAuth     = 2 * time.Second  // deadline before the first valid request
	// restrictedPreAuth is the deadline for a source that is blocked.
	restrictedPreAuth = time.Second
	maxConns          = 64
	// Held (long-poll) requests: an agent holds at most one (a new one
	// replaces the old, so a restarted agent is not locked out by its own
	// dead poll), agents together at most maxAgentPolls, and the operator has
	// its own slots, so an agent cannot starve chat.history.
	maxAgentPolls = 12
	maxOpPolls    = 4
)

// Request is one request line. Raw holds the whole line for handlers that
// need fields beyond the common ones.
type Request struct {
	Type  string `json:"type"`
	Token string `json:"token"`
	State string `json:"state,omitempty"`
	Task  string `json:"task,omitempty"`

	// Chat requests. Operator is the operator token (operator requests carry
	// it instead of Token); Agent names the conversation; Wait is a duration
	// such as "25s" for long-polling.
	Operator string `json:"operator,omitempty"`
	Agent    string `json:"agent,omitempty"`
	Text     string `json:"text,omitempty"`
	After    string `json:"after,omitempty"`
	Wait     string `json:"wait,omitempty"`

	// Streaming. An agent's chat.delta carries Stream (an id of its choice,
	// the same one on its final send), Text to append and Reset to discard
	// what the stream held first. An operator chat.history sets Live to
	// also hear about the reply in progress, with Stream and Seq naming the
	// state it already has.
	Stream string `json:"stream,omitempty"`
	Reset  bool   `json:"reset,omitempty"`
	Live   bool   `json:"live,omitempty"`
	Seq    int    `json:"seq,omitempty"`

	// Join is a one-time join token (type "join", network listener only; it
	// is the request's only credential). CanRotate says the client can store
	// a rotated token (it holds its token in the file AGENTCTL_AGENT_TOKEN_FILE
	// names); serve hands out a pending rotation only to such a client.
	Join      string `json:"join,omitempty"`
	CanRotate bool   `json:"can_rotate,omitempty"`
	// Module limits a "creds" request to one module (empty: every binding).
	Module string `json:"module,omitempty"`

	// Superseded is set by the server (never read from the wire) on a "creds"
	// request whose token is being replaced: it is in its rotation grace
	// period, or a new token is waiting for it.
	Superseded bool `json:"-"`

	// Remote is the peer address of the connection (not part of the wire format).
	Remote string `json:"-"`

	Raw json.RawMessage `json:"-"`
	// Ctx ends when the server shuts down or the client hangs up; handlers
	// that wait must watch it.
	Ctx context.Context `json:"-"`
}

// Response is one response line.
type Response struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
	// ID is the id of the message a send stored; Messages answers recv and
	// chat.history (an empty list on timeout, so it is a pointer).
	ID       string     `json:"id,omitempty"`
	Messages *[]Message `json:"messages,omitempty"`
	// Reset is set when the caller's cursor is newer than the stored
	// conversation: Messages then holds everything stored and the caller
	// should continue from its last id.
	Reset bool `json:"reset,omitempty"`
	// Stream is the reply in progress, in answer to a Live chat.history.
	Stream *StreamInfo `json:"stream,omitempty"`
	// Token and Agent answer a join: the new control token and the agent's
	// name. Rotate carries a rotated control token for the caller to store.
	Token  string `json:"token,omitempty"`
	Agent  string `json:"agent,omitempty"`
	Rotate string `json:"rotate,omitempty"`
	// Creds answers a "creds" request (see creds.go).
	Creds *Creds `json:"creds,omitempty"`
}

// Handler serves one authenticated request for agentID.
type Handler func(agentID string, req *Request) Response

// OpHandler serves one request from the operator (authenticated by the
// operator token, not an agent token).
type OpHandler func(req *Request) Response

// Server is the control server.
type Server struct {
	Socket   string
	Tokens   *Tokens
	Handlers map[string]Handler
	// OpHandlers are the operator requests; see EnableChat.
	OpHandlers map[string]OpHandler
	// Timeout is the per-request read and write deadline once authenticated
	// (default 10s). Before the first valid request it is at most 2s.
	Timeout time.Duration
	// Lock, if set, is taken in Listen and held until Serve returns, so only
	// one server runs at a time. It must not wait: return an error if taken.
	Lock func() (func(), error)
	// Remote, if set, is a second listener (the TLS one) that serves only
	// agent requests: operator requests are refused on it, and failed
	// authentication is throttled per remote IP. Serve closes it.
	Remote net.Listener
	// JoinCheck, if set, runs inside the join transaction: it refuses an
	// agent that is gone or is not a remote agent, and returns its name.
	JoinCheck func(agentID string) (name string, err error)
	// JoinAudit, if set, records a completed join (from is the remote
	// address; replaced says an existing control token was revoked). If it
	// fails the join is undone and refused.
	JoinAudit func(agentID, name, from string, replaced bool) error
	// Logf, if set, receives one summary line when an IP is blocked. It never
	// gets tokens or request contents.
	Logf func(format string, args ...any)
	// OnHeartbeat, if set, is called after every recorded heartbeat, in its own
	// goroutine.
	OnHeartbeat func(agentID string)
	// Now is the clock of the throttle (for tests).
	Now func() time.Time
	// Limits of the network listener; zero means the defaults (maxRemoteConns,
	// maxPreAuthPerIP) and the package pre-auth deadline. For tests.
	MaxRemoteConns, MaxPreAuthPerIP int
	PreAuth                         time.Duration

	throttle *authThrottle
	chat     *Chat
	opHash   string
	ctx      context.Context
	polls    pollSlots

	mu     sync.Mutex
	conns  map[net.Conn]struct{}
	unlock func()
	ours   os.FileInfo // the socket file we created
}

// NewServer returns a server with the heartbeat handler. onFirst, if set,
// audits an agent's first clock-in; it runs in its own goroutine, and if it
// fails it is retried on the agent's next heartbeat.
func NewServer(sock string, tokens *Tokens, store *Store, onFirst func(agentID string) error) *Server {
	s := &Server{Socket: sock, Tokens: tokens, Handlers: map[string]Handler{}, OpHandlers: map[string]OpHandler{}}
	var inflight sync.Map
	s.Handlers["heartbeat"] = func(id string, r *Request) Response {
		if !ValidState(r.State) {
			return Response{Error: "state must be idle, working or blocked"}
		}
		need, err := store.Record(id, r.State, CleanTask(r.Task))
		if err != nil {
			return Response{Error: "could not record heartbeat"}
		}
		if s.OnHeartbeat != nil {
			go func() {
				defer func() { _ = recover() }()
				s.OnHeartbeat(id)
			}()
		}
		if need && onFirst != nil {
			if _, busy := inflight.LoadOrStore(id, true); !busy {
				go func() {
					defer inflight.Delete(id)
					defer func() { _ = recover() }()
					if onFirst(id) == nil {
						_ = store.MarkAudited(id)
					}
				}()
			}
		}
		return Response{OK: true}
	}
	return s
}

// Listen takes the socket: it refuses if another server holds the lock or
// answers on it, removes a stale socket file (never anything else), and
// creates the socket with mode 0600.
func (s *Server) Listen() (net.Listener, error) {
	if err := CheckSocketPath(s.Socket); err != nil {
		return nil, err
	}
	if s.Lock != nil {
		unlock, err := s.Lock()
		if err != nil {
			return nil, err
		}
		s.unlock = unlock
	}
	ln, err := s.listen()
	if err != nil && s.unlock != nil {
		s.unlock()
		s.unlock = nil
	}
	return ln, err
}

func (s *Server) listen() (net.Listener, error) {
	if fi, err := os.Lstat(s.Socket); err == nil {
		if !isSocket(fi) {
			return nil, fmt.Errorf("%s exists and is not a socket: not removing it", s.Socket)
		}
		c, err := net.DialTimeout("unix", s.Socket, time.Second)
		if err == nil {
			c.Close()
			return nil, fmt.Errorf("another `agentctl serve` is already listening on %s", s.Socket)
		}
		if !staleDialErr(err) {
			return nil, fmt.Errorf("cannot tell whether %s is in use (%v): not removing it", s.Socket, err)
		}
		if err := os.Remove(s.Socket); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	ln, err := listenPrivate(s.Socket)
	if err != nil {
		return nil, err
	}
	// We unlink the socket ourselves, and only if it is still ours.
	if ul, ok := ln.(*net.UnixListener); ok {
		ul.SetUnlinkOnClose(false)
	}
	if err := os.Chmod(s.Socket, 0o600); err != nil {
		ln.Close()
		_ = os.Remove(s.Socket)
		return nil, err
	}
	s.ours, _ = os.Lstat(s.Socket)
	return ln, nil
}

func (s *Server) removeSocket() {
	if s.ours == nil {
		return
	}
	if cur, err := os.Lstat(s.Socket); err == nil && os.SameFile(s.ours, cur) {
		_ = os.Remove(s.Socket)
	}
}

// Serve accepts connections until ctx ends, then closes the listener (and
// Remote) and every open connection and removes the socket.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	s.conns = map[net.Conn]struct{}{}
	s.ctx = ctx
	s.throttle = newThrottle(s.Now)
	if s.MaxPreAuthPerIP > 0 {
		s.throttle.maxPreAuth = s.MaxPreAuthPerIP
	}
	var wg sync.WaitGroup
	defer func() {
		s.removeSocket()
		if s.unlock != nil {
			s.unlock()
		}
	}()
	go func() {
		<-ctx.Done()
		ln.Close()
		if s.Remote != nil {
			s.Remote.Close()
		}
		s.mu.Lock()
		for c := range s.conns {
			c.Close()
		}
		s.mu.Unlock()
	}()
	sem := make(chan struct{}, maxConns)
	if s.Remote != nil {
		// The network listener has its own cap: nobody on the network can
		// use up the slots of local agents and the operator.
		n := maxRemoteConns
		if s.MaxRemoteConns > 0 {
			n = s.MaxRemoteConns
		}
		rsem := make(chan struct{}, n)
		wg.Add(2)
		go func() {
			defer wg.Done()
			s.accept(ctx, s.Remote, true, rsem, &wg)
		}()
		go func() { // drop forgotten sources on a timer, not on the accept path
			defer wg.Done()
			t := time.NewTicker(pruneEvery)
			defer t.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-t.C:
					s.throttle.prune()
				}
			}
		}()
	}
	s.accept(ctx, ln, false, sem, &wg)
	wg.Wait()
	return nil
}

// accept runs one accept loop until ctx ends. remote marks the network
// listener.
func (s *Server) accept(ctx context.Context, ln net.Listener, remote bool, sem chan struct{}, wg *sync.WaitGroup) {
	backoff := time.Duration(0)
	for {
		c, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				ln.Close()
				return
			}
			// A temporary error (too many open files, an aborted connection)
			// must not end the server: back off and keep accepting.
			if backoff == 0 {
				backoff = 5 * time.Millisecond
			} else if backoff *= 2; backoff > time.Second {
				backoff = time.Second
			}
			select {
			case <-time.After(backoff):
			case <-ctx.Done():
			}
			continue
		}
		backoff = 0
		var ip string
		var restricted bool
		if remote {
			ip = remoteIP(c)
			var ok bool
			if ok, restricted = s.throttle.begin(ip); !ok {
				c.Close() // too many unauthenticated connections from this source
				continue
			}
		}
		select {
		case sem <- struct{}{}:
		default:
			// At the cap: say so and hang up at once; never block accepting.
			if remote {
				s.throttle.release(ip)
				c.Close() // a TLS client could not read it anyway, and the handshake would block
				continue
			}
			_ = c.SetWriteDeadline(time.Now().Add(100 * time.Millisecond))
			_ = json.NewEncoder(c).Encode(Response{Error: "server busy"})
			go drainClose(c)
			continue
		}
		s.mu.Lock()
		s.conns[c] = struct{}{}
		s.mu.Unlock()
		if ctx.Err() != nil { // shutting down: the sweep may have missed this one
			c.Close()
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			s.handle(c, remote, restricted, ip)
			s.mu.Lock()
			delete(s.conns, c)
			s.mu.Unlock()
		}()
	}
}

func (s *Server) timeout() time.Duration {
	if s.Timeout > 0 {
		return s.Timeout
	}
	return readTimeout
}

func (s *Server) handle(c net.Conn, remote, restricted bool, ip string) {
	defer c.Close()
	// A network connection holds a pre-auth slot of its source until it
	// authenticates or ends.
	pending := remote
	settle := func() {
		if pending {
			pending = false
			s.throttle.release(ip)
		}
	}
	defer settle()
	defer func() { _ = recover() }() // one bad connection must not take the daemon down
	br := bufio.NewReaderSize(c, 4096)
	enc := json.NewEncoder(c)
	enc.SetEscapeHTML(false)
	authed := false
	pre := preAuth
	if s.PreAuth > 0 {
		pre = s.PreAuth
	}
	if restricted && pre > restrictedPreAuth {
		pre = restrictedPreAuth // a blocked source gets one short try
	}
	for {
		d := s.timeout()
		if !authed && d > pre {
			d = pre
		}
		_ = c.SetReadDeadline(time.Now().Add(d))
		line, err := readLine(br, MaxLine)
		if err != nil {
			if errors.Is(err, errTooLong) {
				_ = c.SetWriteDeadline(time.Now().Add(d))
				_ = enc.Encode(Response{Error: "request too large"})
			}
			if remote && !authed {
				s.noteFailure(ip) // failed handshake, pre-auth timeout or hang-up before authenticating
			}
			return // EOF, timeout or oversized: drop the connection
		}
		_ = c.SetWriteDeadline(time.Now().Add(d))
		p := s.prepare(line, remote, c.RemoteAddr().String())
		resp, ok := p.resp, p.ok
		if p.call != nil {
			resp = s.run(c, p, d)
			_ = c.SetWriteDeadline(time.Now().Add(d))
		}
		if err := enc.Encode(resp); err != nil {
			return
		}
		if !ok {
			if remote {
				s.noteFailure(ip)
			}
			return // failed authentication: hang up
		}
		authed = true
		settle()
	}
}

// run calls a handler. A long poll (recv, chat.history) takes a poll slot,
// which is released when it ends, and has its wait added to the write
// deadline. It ends at its own timeout, when it is replaced by a newer poll
// of the same agent (or the oldest of the operator's), or when the server
// stops. A client that hangs up is noticed only then: a read cannot tell a
// closed connection from a half-close (a client that sent its request and
// shut down writing still wants the answer).
func (s *Server) run(c net.Conn, p prepared, d time.Duration) Response {
	if !p.long {
		return p.call(s.baseCtx())
	}
	ctx, cancel := context.WithCancel(s.baseCtx())
	defer cancel()
	release, ok := s.polls.acquire(p.agent, cancel)
	if !ok {
		return Response{Error: "too many waiting requests"}
	}
	defer release()
	if p.wait > 0 {
		_ = c.SetWriteDeadline(time.Now().Add(p.wait + d))
	}
	return p.call(ctx)
}

// pollSlots tracks held requests.
type pollSlots struct {
	mu     sync.Mutex
	agents map[string]*held
	ops    []*held
}

type held struct{ cancel context.CancelFunc }

// acquire takes a slot for agent ("" is the operator). The operator's oldest
// poll and an agent's own previous poll make room by being cancelled; the
// agents' shared cap refuses.
func (ps *pollSlots) acquire(agent string, cancel context.CancelFunc) (func(), bool) {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	h := &held{cancel}
	if agent == "" {
		if len(ps.ops) >= maxOpPolls {
			ps.ops[0].cancel()
			ps.ops = ps.ops[1:]
		}
		ps.ops = append(ps.ops, h)
		return func() {
			ps.mu.Lock()
			defer ps.mu.Unlock()
			for i, x := range ps.ops {
				if x == h {
					ps.ops = append(ps.ops[:i], ps.ops[i+1:]...)
					return
				}
			}
		}, true
	}
	if old := ps.agents[agent]; old != nil {
		old.cancel()
	} else if len(ps.agents) >= maxAgentPolls {
		return nil, false
	}
	if ps.agents == nil {
		ps.agents = map[string]*held{}
	}
	ps.agents[agent] = h
	return func() {
		ps.mu.Lock()
		defer ps.mu.Unlock()
		if ps.agents[agent] == h {
			delete(ps.agents, agent)
		}
	}, true
}

func (s *Server) baseCtx() context.Context {
	if s.ctx != nil {
		return s.ctx
	}
	return context.Background()
}

// prepared is an authenticated request ready to run.
type prepared struct {
	call func(context.Context) Response
	// long marks recv and chat.history: only these may wait.
	long bool
	wait time.Duration
	// agent is the agent id of an agent request ("" for the operator).
	agent string
	resp  Response // the answer when call is nil
	ok    bool     // false if the caller did not authenticate
}

func isLong(typ string) bool { return typ == "recv" || typ == "chat.history" }

// prepare authenticates one line.
func (s *Server) prepare(line []byte, remote bool, from string) prepared {
	var req Request
	if err := json.Unmarshal(line, &req); err != nil {
		return prepared{resp: Response{Error: "invalid JSON"}}
	}
	req.Raw = append(json.RawMessage(nil), line...)
	req.Remote = from
	if req.Type == "join" {
		return s.join(&req, remote)
	}
	long := isLong(req.Type)
	var wait time.Duration
	if long {
		wait, _ = parseWait(req.Wait)
	}
	// Operator requests carry the operator token and agent requests an agent
	// token; neither is accepted for the other's methods.
	if oh := s.OpHandlers[req.Type]; oh != nil {
		if remote {
			// The operator stays on the local socket.
			return prepared{resp: Response{Error: "operator requests are not served on the network listener"}}
		}
		if !s.operatorOK(req.Operator) {
			return prepared{resp: Response{Error: ErrUnauthorized.Error()}}
		}
		return prepared{call: func(ctx context.Context) Response { req.Ctx = ctx; return oh(&req) }, long: long, wait: wait, ok: true}
	}
	id, ok, kind := s.Tokens.verify(req.Token)
	if !ok {
		return prepared{resp: Response{Error: ErrUnauthorized.Error()}}
	}
	h := s.Handlers[req.Type]
	if h == nil {
		return prepared{resp: Response{Error: "unknown request type"}, agent: id, ok: true}
	}
	return prepared{call: func(ctx context.Context) Response {
		req.Ctx = ctx
		rotate := ""
		switch {
		case kind == kindNext:
			_ = s.Tokens.Promote(id, req.Token) // first use of the new token: the old one ends now
		case kind == kindCurrent && req.CanRotate:
			// CanRotate is only a hint (anyone can set it); the safety is that
			// this hands out the one token minted at rotation time, never a new one.
			rotate = s.Tokens.PendingFor(id, req.Token)
		}
		if req.Type == "creds" {
			req.Superseded = kind == kindOld || (kind == kindCurrent && s.Tokens.PendingFor(id, req.Token) != "")
		}
		resp := h(id, &req)
		resp.Rotate = rotate
		return resp
	}, long: long, wait: wait, agent: id, ok: true}
}

// join answers the pre-auth join request. Every refusal is the same
// answer, and a refusal counts as a failed authentication.
func (s *Server) join(req *Request, remote bool) prepared {
	if !remote {
		return prepared{resp: Response{Error: "join is only served on the network listener"}}
	}
	bad := prepared{resp: Response{Error: ErrBadJoin.Error()}, ok: false} // ok false: counted as a failed authentication
	check := s.JoinCheck
	if check == nil {
		check = func(string) (string, error) { return "", nil }
	}
	id, name, tok, replaced, undo, err := s.Tokens.JoinUndo(req.Join, check)
	if err != nil {
		if !errors.Is(err, ErrBadJoin) && s.Logf != nil {
			s.Logf("agentctl serve: join failed: %v", err) // never carries the token
		}
		return bad
	}
	if s.JoinAudit != nil {
		if err := s.JoinAudit(id, name, req.Remote, replaced); err != nil {
			if uerr := undo(); uerr != nil && s.Logf != nil { // no audit entry, no new token; the previous one comes back
				s.Logf("agentctl serve: could not restore the previous token of %s: %v", name, uerr)
			}
			if s.Logf != nil {
				s.Logf("agentctl serve: join of %s refused, could not write the audit entry: %v", name, err)
			}
			return prepared{resp: Response{Error: "join failed: could not record it; ask the operator to enrol again"}}
		}
	}
	return prepared{resp: Response{OK: true, Token: tok, Agent: name}, ok: true}
}

// noteFailure counts a failed authentication from c's IP and logs one line
// when that starts a block.
func (s *Server) noteFailure(ip string) {
	if s.throttle.fail(ip) && s.Logf != nil {
		s.Logf("agentctl serve: blocking %s for %s after %d failed authentications", ip, blockFor, maxFails)
	}
}

var errTooLong = errors.New("line too long")

// readLine reads up to and excluding '\n', failing if it exceeds max bytes.
func readLine(br *bufio.Reader, max int) ([]byte, error) {
	var buf []byte
	for {
		frag, err := br.ReadSlice('\n')
		buf = append(buf, frag...)
		if len(buf) > max+1 {
			return nil, errTooLong
		}
		if err == nil {
			return buf[:len(buf)-1], nil
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			return nil, err
		}
	}
}

// drainClose half-closes c and discards what the client already sent before
// closing it. Closing a socket with unread data makes Windows send a reset,
// which can destroy the reply before the client reads it.
func drainClose(c net.Conn) {
	if uc, ok := c.(*net.UnixConn); ok {
		_ = uc.CloseWrite()
	}
	_ = c.SetReadDeadline(time.Now().Add(time.Second))
	_, _ = io.Copy(io.Discard, io.LimitReader(c, MaxLine))
	c.Close()
}
