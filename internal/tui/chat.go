package tui

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/cursor"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/control"
)

// chatWait is how long one long poll is held; tests shorten it.
var chatWait = 25 * time.Second

// streamCursor marks the end of a reply that is still being written.
const streamCursor = "▍"

// chatRetry is the pause before polling again after an error (serve down).
var chatRetry = 2 * time.Second

type (
	// chatPollMsg is the answer to one poll. gen says which pane opening
	// asked: answers for a pane that was closed (or reopened) are ignored.
	chatPollMsg struct {
		gen   int
		msgs  []control.Message
		reset bool // the stored conversation is older than our cursor: msgs is all of it
		// stream is the reply being written right now (nil: none).
		stream *control.StreamInfo
		err    error
	}
	chatSentMsg struct {
		gen int
		err error
	}
	chatRetryMsg struct{ gen int }
)

type chatState struct {
	open   bool
	gen    int // grows with every opening, never reset
	name   string
	id     string
	msgs   []control.Message
	after  string
	stream *control.StreamInfo // the agent's reply in progress, memory only on the server
	loaded bool                // the first poll (the history) has come back
	err    string
	input  textinput.Model
	cancel context.CancelFunc
	ctx    context.Context
}

func (m *Model) openChat(name, id string) tea.Cmd {
	in := textinput.New()
	in.Prompt = "> "
	in.Placeholder = "message (enter sends, esc closes)"
	in.CharLimit = control.MaxText
	in.Cursor.SetMode(cursor.CursorStatic)
	in.Focus()
	ctx, cancel := context.WithCancel(context.Background())
	m.chat = chatState{open: true, gen: m.chat.gen + 1, name: name, id: id, input: in, ctx: ctx, cancel: cancel}
	return chatPollCmd(m.app, ctx, m.chat.gen, id, "", 0, nil)
}

func (m *Model) closeChat() {
	if m.chat.cancel != nil {
		m.chat.cancel()
	}
	m.chat = chatState{gen: m.chat.gen}
}

// chatPollCmd asks for messages after an id, holding up to wait.
// seen is the reply in progress the pane already shows: the poll also ends
// when that changes.
func chatPollCmd(a *app.App, ctx context.Context, gen int, agent, after string, wait time.Duration, seen *control.StreamInfo) tea.Cmd {
	return func() tea.Msg {
		req := control.Request{Type: "chat.history", Agent: agent, After: after, Live: true}
		if seen != nil {
			req.Stream, req.Seq = seen.ID, seen.Seq
		}
		r, err := a.ChatCall(ctx, req, wait)
		if err != nil {
			return chatPollMsg{gen: gen, err: err}
		}
		var msgs []control.Message
		if r.Messages != nil {
			msgs = *r.Messages
		}
		return chatPollMsg{gen: gen, msgs: msgs, reset: r.Reset, stream: r.Stream}
	}
}

func chatSendCmd(a *app.App, ctx context.Context, gen int, agent, text string) tea.Cmd {
	return func() tea.Msg {
		_, err := a.ChatCall(ctx, control.Request{Type: "chat.send", Agent: agent, Text: text}, 0)
		return chatSentMsg{gen: gen, err: err}
	}
}

func (m *Model) chatLive(gen int) bool { return m.chat.open && m.chat.gen == gen }

func (m *Model) nextPoll() tea.Cmd {
	return chatPollCmd(m.app, m.chat.ctx, m.chat.gen, m.chat.id, m.chat.after, chatWait, m.chat.stream)
}

func (m *Model) onChatPoll(msg chatPollMsg) (tea.Model, tea.Cmd) {
	if !m.chatLive(msg.gen) {
		return m, nil // a poll of a pane that is closed or was reopened
	}
	if msg.err != nil {
		if errors.Is(msg.err, context.Canceled) {
			return m, nil
		}
		m.chat.err = msg.err.Error()
		gen := msg.gen
		return m, tea.Tick(chatRetry, func(time.Time) tea.Msg { return chatRetryMsg{gen} })
	}
	m.chat.err = ""
	m.chat.loaded = true
	if msg.reset {
		// The conversation was replaced while the pane was open. Start over
		// from what the server sent; asking again with the old cursor would
		// get the same answer at once.
		m.chat.msgs, m.chat.after = nil, ""
	}
	last, _ := strconv.Atoi(m.chat.after)
	for _, x := range msg.msgs {
		if n, _ := strconv.Atoi(x.ID); n > last {
			m.chat.msgs = append(m.chat.msgs, x)
			last = n
			m.chat.after = x.ID
		}
	}
	// The reply in progress is what the server says it is now; the final
	// message, which arrives in the same answer, ends it.
	m.chat.stream = msg.stream
	return m, m.nextPoll()
}

func (m *Model) onChatRetry(msg chatRetryMsg) (tea.Model, tea.Cmd) {
	if !m.chatLive(msg.gen) {
		return m, nil
	}
	if !m.chat.loaded {
		return m, chatPollCmd(m.app, m.chat.ctx, m.chat.gen, m.chat.id, "", 0, nil)
	}
	return m, m.nextPoll()
}

func (m *Model) onChatSent(msg chatSentMsg) (tea.Model, tea.Cmd) {
	if m.chatLive(msg.gen) && msg.err != nil {
		m.chat.err = "not sent: " + msg.err.Error()
	}
	return m, nil
}

func (m *Model) chatKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch k.String() {
	case "esc":
		m.closeChat()
		return m, nil
	case "enter":
		text := strings.TrimSpace(m.chat.input.Value())
		if text == "" {
			return m, nil
		}
		m.chat.input.SetValue("")
		return m, chatSendCmd(m.app, m.chat.ctx, m.chat.gen, m.chat.id, text)
	}
	var cmd tea.Cmd
	m.chat.input, cmd = m.chat.input.Update(k)
	return m, cmd
}

// wrapLines splits text into lines of at most w runes.
func wrapLines(s string, w int) []string {
	if w < 8 {
		w = 8
	}
	var out []string
	for _, para := range strings.Split(strings.ReplaceAll(s, "\t", "  "), "\n") {
		r := []rune(para)
		if len(r) == 0 {
			out = append(out, "")
		}
		for len(r) > 0 {
			n := min(len(r), w)
			if n < len(r) { // break at the last space when there is one
				if i := strings.LastIndex(string(r[:n]), " "); i > 0 {
					n = len([]rune(string(r[:n])[:i])) + 1
				}
			}
			out = append(out, strings.TrimRight(string(r[:n]), " "))
			r = r[n:]
		}
	}
	return out
}

func (m *Model) chatView() (string, string) {
	c := &m.chat
	var b strings.Builder
	b.WriteString(titleStyle.Render("Chat with "+c.name) + dimStyle.Render("  messages stay on this machine") + "\n\n")
	var lines []string
	for _, x := range c.msgs {
		who, st := "you", keyStyle
		if x.From == control.FromAgent {
			who, st = c.name, headStyle
		}
		if x.Kind == control.KindAlert { // agentctl's own alert, never the agent's words
			who, st = "agentctl alert", warnStyle
		}
		head := st.Render(who) + dimStyle.Render("  "+x.Time.Local().Format("15:04"))
		lines = append(lines, head)
		for _, l := range wrapLines(x.Text, m.width-4) {
			lines = append(lines, "  "+l)
		}
	}
	if c.stream != nil && c.stream.Text != "" {
		lines = append(lines, headStyle.Render(c.name)+dimStyle.Render("  writing..."))
		body := wrapLines(strings.TrimSpace(c.stream.Text), m.width-4)
		// A plain, still cursor: nothing blinks, so it is the same with
		// animations off.
		body[len(body)-1] += dimStyle.Render(streamCursor)
		for _, l := range body {
			lines = append(lines, "  "+l)
		}
	}
	if c.loaded && len(lines) == 0 {
		lines = append(lines, dimStyle.Render("No messages yet. The agent reads them with `agentctl inbox` (see docs/chat.md)."))
	}
	if !c.loaded && c.err == "" {
		lines = append(lines, dimStyle.Render("loading..."))
	}
	room := max(1, m.bodyHeight()-5)
	if len(lines) > room {
		lines = lines[len(lines)-room:]
	}
	for _, l := range lines {
		b.WriteString(l + "\n")
	}
	for i := len(lines); i < room; i++ {
		b.WriteString("\n")
	}
	if c.err != "" {
		b.WriteString(errStyle.Render(trunc(c.err, m.width)) + "\n")
	} else {
		b.WriteString("\n")
	}
	c.input.Width = max(10, m.width-6)
	b.WriteString(c.input.View() + "\n")
	return b.String(), hints("enter", "send", "esc", "close")
}

// chatMsg routes the results of the chat commands; the detail screen owns
// the pane, so it registers this as its message handler.
func (m *Model) chatMsg(msg tea.Msg) (tea.Cmd, bool) {
	var cmd tea.Cmd
	switch msg := msg.(type) {
	case chatPollMsg:
		_, cmd = m.onChatPoll(msg)
	case chatSentMsg:
		_, cmd = m.onChatSent(msg)
	case chatRetryMsg:
		_, cmd = m.onChatRetry(msg)
	default:
		return nil, false
	}
	return cmd, true
}
