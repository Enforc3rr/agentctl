package tui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/control"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/workspace"
)

// chatRig is a workspace in a short path with one agent and a running server.
func chatRig(t *testing.T) (*Model, *control.Chat, func()) {
	t.Helper()
	dir, err := os.MkdirTemp("", "ac")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	t.Setenv("AGENTCTL_IDENTITY_FILE", filepath.Join(dir, "id.txt"))
	t.Setenv("AGENTCTL_IDENTITY", "")
	t.Setenv("AGENTCTL_CACHE_DIR", filepath.Join(dir, "cache"))
	ws, err := workspace.Init(filepath.Join(dir, "w"), "fleet", "tester")
	if err != nil {
		t.Fatal(err)
	}
	a := &app.App{WS: ws, Ctx: context.Background()}
	if _, err := a.CreateAgent(app.CreateAgentOpts{Name: "alpha", Kind: model.KindCustom, Runtime: model.Runtime{Type: "none"}}); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(ws.LocalPath(), 0o700); err != nil {
		t.Fatal(err)
	}
	srv := control.NewServer(a.ControlSocket(), a.ControlTokens(), a.HeartbeatStore(), nil)
	ln, err := srv.Listen()
	if err != nil {
		t.Fatal(err)
	}
	op, err := control.NewOperatorToken(a.OperatorTokenPath())
	if err != nil {
		t.Fatal(err)
	}
	chat := a.ChatStore()
	srv.EnableChat(chat, control.HashToken(op), a.ResolveAgentID)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = srv.Serve(ctx, ln); close(done) }()
	var once bool
	stop := func() {
		if !once {
			once = true
			cancel()
			<-done
		}
	}
	t.Cleanup(stop)

	old := chatWait
	chatWait = 3 * time.Second
	t.Cleanup(func() { chatWait = old })
	oldR := chatRetry
	chatRetry = time.Millisecond
	t.Cleanup(func() { chatRetry = oldR })

	m := New(a)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m.Update(loadCmd(a)())
	m.Update(key("enter")) // open the agent
	if m.screen != scrDetail {
		t.Fatalf("screen = %v", m.screen)
	}
	return m, chat, stop
}

// result runs a command in the background and returns its message.
func result(cmd tea.Cmd) <-chan tea.Msg {
	ch := make(chan tea.Msg, 1)
	go func() { ch <- cmd() }()
	return ch
}

func recvMsg(t *testing.T, ch <-chan tea.Msg) tea.Msg {
	t.Helper()
	select {
	case m := <-ch:
		return m
	case <-time.After(5 * time.Second):
		t.Fatal("command did not finish")
		return nil
	}
}

func TestChatPane(t *testing.T) {
	m, chat, _ := chatRig(t)
	id := m.detail.agentID
	_, _ = chat.Append(id, control.FromOperator, "earlier")

	_, cmd := m.Update(key("c"))
	if !m.chat.open || !m.typing() {
		t.Fatal("pane not open")
	}
	// history arrives, then a long poll is issued
	_, next := m.Update(recvMsg(t, result(cmd)))
	if len(m.chat.msgs) != 1 || m.chat.msgs[0].Text != "earlier" || next == nil {
		t.Fatalf("history = %+v", m.chat.msgs)
	}
	poll := result(next)

	// typing letters (even q and ?) goes to the input; enter sends
	for _, r := range "hi q?" {
		m.Update(key(string(r)))
	}
	if !m.chat.open || m.chat.input.Value() != "hi q?" {
		t.Fatalf("input = %q open=%v", m.chat.input.Value(), m.chat.open)
	}
	_, send := m.Update(key("enter"))
	if m.chat.input.Value() != "" {
		t.Fatal("input not cleared")
	}
	if sm := recvMsg(t, result(send)); sm.(chatSentMsg).err != nil {
		t.Fatal(sm)
	}
	// the pending poll wakes with our own message, then the agent's reply
	_, next = m.Update(recvMsg(t, poll))
	if len(m.chat.msgs) != 2 || m.chat.msgs[1].Text != "hi q?" {
		t.Fatalf("after send = %+v", m.chat.msgs)
	}
	poll = result(next)
	_, _ = chat.Append(id, control.FromAgent, "live answer")
	_, next = m.Update(recvMsg(t, poll))
	if len(m.chat.msgs) != 3 || m.chat.msgs[2].From != control.FromAgent {
		t.Fatalf("reply = %+v", m.chat.msgs)
	}
	if v := m.View(); !strings.Contains(v, "live answer") || !strings.Contains(v, "Chat with alpha") {
		t.Fatalf("view:\n%s", v)
	}
	// a duplicate delivery changes nothing
	m.Update(chatPollMsg{gen: m.chat.gen, msgs: m.chat.msgs})
	if len(m.chat.msgs) != 3 {
		t.Fatalf("duplicates added: %+v", m.chat.msgs)
	}

	// close with a poll in flight: the poll is cancelled, its late answer ignored
	poll = result(next)
	oldGen := m.chat.gen
	m.Update(key("esc"))
	if m.chat.open || m.typing() {
		t.Fatal("pane still open")
	}
	late := recvMsg(t, poll)
	if _, cmd := m.Update(late); cmd != nil || len(m.chat.msgs) != 0 {
		t.Fatalf("stale poll handled: cmd=%v msgs=%v", cmd != nil, m.chat.msgs)
	}
	// reopen: an answer from the old opening must not leak in
	_, cmd = m.Update(key("c"))
	if m.chat.gen == oldGen {
		t.Fatal("generation not advanced")
	}
	_, cmd2 := m.Update(chatPollMsg{gen: oldGen, msgs: []control.Message{{ID: "9", From: control.FromAgent, Text: "ghost"}}})
	if cmd2 != nil || len(m.chat.msgs) != 0 {
		t.Fatal("old generation accepted")
	}
	m.Update(recvMsg(t, result(cmd)))
	if len(m.chat.msgs) != 3 {
		t.Fatalf("history after reopen = %+v", m.chat.msgs)
	}
	m.Update(key("esc"))
	if m.screen != scrDetail {
		t.Fatal("esc should only close the pane")
	}
}

func TestChatPaneServeDown(t *testing.T) {
	m, _, stop := chatRig(t)
	stop()
	_ = os.Remove(m.app.OperatorTokenPath())
	_, cmd := m.Update(key("c"))
	_, retry := m.Update(recvMsg(t, result(cmd)))
	if retry == nil || !strings.Contains(m.View(), "agentctl serve is not running") {
		t.Fatalf("view:\n%s", m.View())
	}
	// typing and sending report the problem instead of hanging
	m.Update(key("x"))
	_, send := m.Update(key("enter"))
	m.Update(recvMsg(t, result(send)))
	if !strings.Contains(m.chat.err, "not sent") {
		t.Fatalf("err = %q", m.chat.err)
	}
	m.Update(key("esc"))
}

func TestChatPaneReset(t *testing.T) {
	m, chat, _ := chatRig(t)
	id := m.detail.agentID
	_, _ = chat.Append(id, control.FromOperator, "a")
	_, _ = chat.Append(id, control.FromAgent, "b")
	_, cmd := m.Update(key("c"))
	_, next := m.Update(recvMsg(t, result(cmd)))
	if m.chat.after != "2" || next == nil {
		t.Fatalf("after = %q", m.chat.after)
	}
	// The conversation is replaced while the pane is open and the server
	// answers the stale cursor with a reset: the pane starts over from the
	// answer and its next poll waits instead of asking again at once.
	_ = chat.Remove(id)
	_, _ = chat.Append(id, control.FromAgent, "fresh")
	stale := chatPollCmd(m.app, m.chat.ctx, m.chat.gen, id, "2", 0, nil)
	_, next = m.Update(recvMsg(t, result(stale)))
	if len(m.chat.msgs) != 1 || m.chat.msgs[0].Text != "fresh" || m.chat.after != "1" || next == nil {
		t.Fatalf("after reset: msgs=%+v after=%q", m.chat.msgs, m.chat.after)
	}
	start := time.Now()
	poll := result(next)
	select {
	case msg := <-poll:
		t.Fatalf("poll after reset answered at once (busy loop): %+v", msg)
	case <-time.After(300 * time.Millisecond):
	}
	_ = start
	m.Update(key("esc")) // cancels the held poll
	if _, c := m.Update(recvMsg(t, poll)); c != nil {
		t.Fatal("cancelled poll should end the loop")
	}
}

func TestChatPaneShowsReplyInProgress(t *testing.T) {
	m, chat, _ := chatRig(t)
	id := m.detail.agentID
	_, cmd := m.Update(key("c"))
	_, next := m.Update(recvMsg(t, result(cmd)))
	poll := result(next)
	// a delta wakes the poll; the pane shows the text with a cursor
	if err := chat.Delta(id, "s1", "Working on it", false); err != nil {
		t.Fatal(err)
	}
	_, next = m.Update(recvMsg(t, poll))
	if v := m.View(); !strings.Contains(v, "Working on it"+streamCursor) || len(m.chat.msgs) != 0 {
		t.Fatalf("view:\n%s", v)
	}
	// the next poll carries what the pane has, so it waits for the next change
	poll = result(next)
	_ = chat.Delta(id, "s1", " now", false)
	_, next = m.Update(recvMsg(t, poll))
	if v := m.View(); !strings.Contains(v, "Working on it now"+streamCursor) {
		t.Fatalf("view:\n%s", v)
	}
	// the final message replaces it: shown once, no cursor
	poll = result(next)
	_, _ = chat.AppendStream(id, control.FromAgent, "Working on it now. Done.", "s1")
	m.Update(recvMsg(t, poll))
	v := m.View()
	if strings.Contains(v, streamCursor) || strings.Contains(v, "writing...") || strings.Count(v, "Working on it") != 1 || len(m.chat.msgs) != 1 {
		t.Fatalf("after final:\n%s", v)
	}
	m.Update(key("esc"))
}

// The cursor is a plain glyph: it looks the same with animations on and off
// and nothing ticks for it.
func TestChatPaneCursorIgnoresAnimationSetting(t *testing.T) {
	var views []string
	for _, anim := range []bool{false, true} {
		m, _, _ := chatRig(t)
		m.SetAnimations(anim)
		m.Update(key("c"))
		m.Update(chatPollMsg{gen: m.chat.gen, stream: &control.StreamInfo{ID: "s", Seq: 1, Text: "typing"}})
		views = append(views, stripANSI(m.View()))
		if !strings.Contains(views[len(views)-1], "typing"+streamCursor) {
			t.Fatalf("anim=%v:\n%s", anim, views[len(views)-1])
		}
	}
	if views[0] != views[1] {
		t.Fatal("the pane differs with animations on")
	}
}
