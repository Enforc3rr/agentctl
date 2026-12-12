package control

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"sync"
	"time"
)

const (
	// MaxLine is the longest request line the server accepts.
	MaxLine     = 64 << 10
	readTimeout = 10 * time.Second // default per-request read and write deadline
	maxConns    = 64
)

// Request is one request line. Raw holds the whole line for handlers that
// need fields beyond the common ones.
type Request struct {
	Type  string `json:"type"`
	Token string `json:"token"`
	State string `json:"state,omitempty"`
	Task  string `json:"task,omitempty"`

	Raw json.RawMessage `json:"-"`
}

// Response is one response line.
type Response struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

// Handler serves one authenticated request for agentID.
type Handler func(agentID string, req *Request) Response

// Server is the control server.
type Server struct {
	Socket   string
	Tokens   *Tokens
	Handlers map[string]Handler
	// Timeout is the per-request read and write deadline (default 10s).
	Timeout time.Duration

	mu    sync.Mutex
	conns map[net.Conn]struct{}
}

// NewServer returns a server with the heartbeat handler. onFirst, if set, is
// called (in its own goroutine) the first time an agent clocks in.
func NewServer(sock string, tokens *Tokens, store *Store, onFirst func(agentID string)) *Server {
	s := &Server{Socket: sock, Tokens: tokens, Handlers: map[string]Handler{}}
	s.Handlers["heartbeat"] = func(id string, r *Request) Response {
		if !ValidState(r.State) {
			return Response{Error: "state must be idle, working or blocked"}
		}
		first, err := store.Record(id, r.State, CleanTask(r.Task))
		if err != nil {
			return Response{Error: "could not record heartbeat"}
		}
		if first && onFirst != nil {
			go onFirst(id)
		}
		return Response{OK: true}
	}
	return s
}

// Listen takes the socket: it refuses if another server answers on it,
// removes a stale socket file, and creates the socket with mode 0600.
func (s *Server) Listen() (net.Listener, error) {
	if err := CheckSocketPath(s.Socket); err != nil {
		return nil, err
	}
	if c, err := net.DialTimeout("unix", s.Socket, time.Second); err == nil {
		c.Close()
		return nil, fmt.Errorf("another `agentctl serve` is already listening on %s", s.Socket)
	}
	if err := os.Remove(s.Socket); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	// Bind under a restrictive umask where possible; chmod covers the rest.
	ln, err := listenPrivate(s.Socket)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(s.Socket, 0o600); err != nil {
		ln.Close()
		return nil, err
	}
	return ln, nil
}

// Serve accepts connections until ctx ends, then closes the listener and every
// open connection and removes the socket.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	s.conns = map[net.Conn]struct{}{}
	var wg sync.WaitGroup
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
	for {
		c, err := ln.Accept()
		if err != nil {
			wg.Wait()
			_ = os.Remove(s.Socket)
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		select {
		case sem <- struct{}{}:
		default:
			c.Close() // too many connections
			continue
		}
		s.mu.Lock()
		s.conns[c] = struct{}{}
		s.mu.Unlock()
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
	br := bufio.NewReaderSize(c, 4096)
	enc := json.NewEncoder(c)
	for {
		_ = c.SetReadDeadline(time.Now().Add(s.timeout()))
		line, err := readLine(br, MaxLine)
		if err != nil {
			if errors.Is(err, errTooLong) {
				_ = c.SetWriteDeadline(time.Now().Add(s.timeout()))
				_ = enc.Encode(Response{Error: "request too large"})
			}
			return // EOF, timeout or oversized: drop the connection
		}
		_ = c.SetWriteDeadline(time.Now().Add(s.timeout()))
		if err := enc.Encode(s.dispatch(line)); err != nil {
			return
		}
	}
}

func (s *Server) dispatch(line []byte) Response {
	var req Request
	if err := json.Unmarshal(line, &req); err != nil {
		return Response{Error: "invalid JSON"}
	}
	req.Raw = append(json.RawMessage(nil), line...)
	id, ok := s.Tokens.Verify(req.Token)
	if !ok {
		return Response{Error: "unauthorized"}
	}
	h := s.Handlers[req.Type]
	if h == nil {
		return Response{Error: "unknown request type"}
	}
	return h(id, &req)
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
