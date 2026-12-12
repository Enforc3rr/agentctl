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
	maxConns    = 64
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

	chat   *Chat
	opHash string
	ctx    context.Context
	polls  chan struct{} // slots for requests held open (long polls)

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

// Serve accepts connections until ctx ends, then closes the listener and every
// open connection and removes the socket.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	s.conns = map[net.Conn]struct{}{}
	s.ctx = ctx
	s.polls = make(chan struct{}, maxPolls)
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
		s.mu.Lock()
		for c := range s.conns {
			c.Close()
		}
		s.mu.Unlock()
	}()
	sem := make(chan struct{}, maxConns)
	backoff := time.Duration(0)
	for {
		c, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				ln.Close()
				wg.Wait()
				return nil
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
		select {
		case sem <- struct{}{}:
		default:
			// At the cap: say so and hang up at once; never block accepting.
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
			s.handle(c)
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

func (s *Server) handle(c net.Conn) {
	defer c.Close()
	defer func() { _ = recover() }() // one bad connection must not take the daemon down
	br := bufio.NewReaderSize(c, 4096)
	enc := json.NewEncoder(c)
	authed := false
	for {
		d := s.timeout()
		if !authed && d > preAuth {
			d = preAuth
		}
		_ = c.SetReadDeadline(time.Now().Add(d))
		line, err := readLine(br, MaxLine)
		if err != nil {
			if errors.Is(err, errTooLong) {
				_ = c.SetWriteDeadline(time.Now().Add(d))
				_ = enc.Encode(Response{Error: "request too large"})
			}
			return // EOF, timeout or oversized: drop the connection
		}
		_ = c.SetWriteDeadline(time.Now().Add(d))
		call, wait, resp, ok := s.prepare(line)
		if call != nil {
			resp = s.run(c, br, call, wait, d)
			_ = c.SetWriteDeadline(time.Now().Add(d))
		}
		if err := enc.Encode(resp); err != nil {
			return
		}
		if !ok {
			return // failed authentication: hang up
		}
		authed = true
	}
}

// run calls a handler. A request that waits (long poll) takes one of a few
// slots, gets the wait added to its deadline, and is cancelled when the
// server stops or the client hangs up.
func (s *Server) run(c net.Conn, br *bufio.Reader, call func(context.Context) Response, wait, d time.Duration) Response {
	if wait <= 0 {
		return call(s.baseCtx())
	}
	select {
	case s.polls <- struct{}{}:
		defer func() { <-s.polls }()
	default:
		return Response{Error: "too many waiting requests"}
	}
	ctx, cancel := context.WithCancel(s.baseCtx())
	defer cancel()
	_ = c.SetReadDeadline(time.Now().Add(wait + d))
	_ = c.SetWriteDeadline(time.Now().Add(wait + d))
	done := make(chan struct{})
	go func() {
		defer close(done)
		// Nothing more is expected from the client while it waits: a read
		// that fails means it hung up.
		if _, err := br.Peek(1); err != nil && !errors.Is(err, os.ErrDeadlineExceeded) {
			cancel()
		}
	}()
	resp := call(ctx)
	_ = c.SetReadDeadline(time.Now()) // unblock the watcher
	<-done
	return resp
}

func (s *Server) baseCtx() context.Context {
	if s.ctx != nil {
		return s.ctx
	}
	return context.Background()
}

// prepare authenticates one line. If call is not nil the request is valid and
// call runs its handler (wait is how long it may hold the connection);
// otherwise resp is the answer. ok is false if the caller did not
// authenticate.
func (s *Server) prepare(line []byte) (call func(context.Context) Response, wait time.Duration, resp Response, ok bool) {
	var req Request
	if err := json.Unmarshal(line, &req); err != nil {
		return nil, 0, Response{Error: "invalid JSON"}, false
	}
	req.Raw = append(json.RawMessage(nil), line...)
	wait, _ = parseWait(req.Wait)
	// Operator requests carry the operator token and agent requests an agent
	// token; neither is accepted for the other's methods.
	if oh := s.OpHandlers[req.Type]; oh != nil {
		if !s.operatorOK(req.Operator) {
			return nil, 0, Response{Error: ErrUnauthorized.Error()}, false
		}
		return func(ctx context.Context) Response { req.Ctx = ctx; return oh(&req) }, wait, Response{}, true
	}
	id, ok := s.Tokens.Verify(req.Token)
	if !ok {
		return nil, 0, Response{Error: ErrUnauthorized.Error()}, false
	}
	h := s.Handlers[req.Type]
	if h == nil {
		return nil, 0, Response{Error: "unknown request type"}, true
	}
	return func(ctx context.Context) Response { req.Ctx = ctx; return h(id, &req) }, wait, Response{}, true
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
