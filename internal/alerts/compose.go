package alerts

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Enforc3rr/agentctl/internal/model"
)

// MaxBody is the most characters of an agent's own words in a message.
const MaxBody = 500

// Event is one message to send. Everything but Body is written by agentctl;
// Body is the agent's summary of its own run and is never trusted.
type Event struct {
	Agent string
	Level string // ok, warning, alert, failed, unknown
	Act   Action // change, remind, recover, or "" for tests and notices
	Time  time.Time
	Body  string
	// Subject says what the event is about when it is not a run: "cloud access
	// renewal". Empty for a scheduled run.
	Subject string
	// Notice is a fixed sentence from agentctl (the muted notice, a test).
	Notice string
	Since  time.Time // reminders: when the level began
	// Late is how long the message was held back (by the rate limit or a
	// failing webhook); it is said in the message when it is a few minutes or more.
	Late time.Duration
}

// Clean makes untrusted text safe for any channel: control characters, line
// breaks and invisible characters that reorder or hide text become spaces or
// disappear, runs of spaces collapse, and it is cut to max characters.
func Clean(s string, max int) string {
	s = strings.ToValidUTF8(s, "")
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\r' || r == '\t':
			return ' '
		case unicode.IsControl(r), r == 0x200B, r == 0x200C, r == 0x200D, r == 0x200E, r == 0x200F,
			(r >= 0x202A && r <= 0x202E), (r >= 0x2060 && r <= 0x2064), (r >= 0x2066 && r <= 0x2069), r == 0xFEFF,
			r == 0x2028, r == 0x2029:
			return -1
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) > max {
		s = string([]rune(s)[:max]) + "…"
	}
	return s
}

const zwsp = "​"

// defang stops a chat service from turning agent text into a mention or a
// link: an @ is followed by an invisible space and "://" is broken. (The
// characters it adds come after Clean, so they survive.)
func defang(s string) string {
	s = strings.ReplaceAll(s, "@", "@"+zwsp)
	s = strings.ReplaceAll(s, "://", ":/"+zwsp+"/")
	s = strings.ReplaceAll(s, "www.", "www"+zwsp+".")
	return s
}

// escapeSlack neutralises Slack's markup: <!channel>, <@U123>, <http://x|text>
// and entities all start with a character it escapes.
func escapeSlack(s string) string {
	s = strings.ReplaceAll(s, "&", "&amp;")
	s = strings.ReplaceAll(s, "<", "&lt;")
	s = strings.ReplaceAll(s, ">", "&gt;")
	return defang(s)
}

// escapeDiscord neutralises Discord's markdown and its <@id>, <#id>, <@&role>
// and <:emoji:> forms.
func escapeDiscord(s string) string {
	var b strings.Builder
	for _, r := range s {
		if strings.ContainsRune("\\*_~`|>#[]()<:", r) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return defang(b.String())
}

func levelWord(level string) string {
	switch level {
	case model.LevelOK, model.LevelWarning, model.LevelAlert, model.LevelFailed, model.LevelUnknown:
		return level
	}
	return model.LevelUnknown
}

// Title is the line agentctl writes itself.
func (e Event) Title() string {
	if e.Notice != "" {
		return e.Notice
	}
	lv := levelWord(e.Level)
	who := Clean(e.Agent, 60)
	if e.Subject != "" {
		who += " " + e.Subject
		switch {
		case e.Act == ActRecover:
			return fmt.Sprintf("agentctl: %s works again (%s)", who, e.when())
		case e.Act == ActRemind:
			return fmt.Sprintf("agentctl: %s still failing, since %s (reminder, %s)", who, e.sinceText(), e.when())
		}
		return fmt.Sprintf("agentctl: %s failing (%s)", who, e.when())
	}
	switch e.Act {
	case ActRecover:
		return fmt.Sprintf("agentctl: %s is back to ok (%s)", who, e.when())
	case ActRemind:
		return fmt.Sprintf("agentctl: %s is still %s, since %s (reminder, %s)", who, lv, e.sinceText(), e.when())
	}
	return fmt.Sprintf("agentctl: %s reports %s (%s)", who, lv, e.when())
}

func (e Event) when() string {
	t := e.Time.UTC().Format("15:04 UTC 2006-01-02")
	if e.Late >= 2*time.Minute {
		t += fmt.Sprintf(", %s late", lateText(e.Late))
	}
	return t
}

func lateText(d time.Duration) string {
	switch {
	case d >= 36*time.Hour:
		return fmt.Sprintf("%d days", int(d/(24*time.Hour)))
	case d >= 2*time.Hour:
		return fmt.Sprintf("%d hours", int(d/time.Hour))
	}
	return fmt.Sprintf("%d minutes", int(d/time.Minute))
}
func (e Event) sinceText() string {
	if e.Since.IsZero() {
		return "an earlier run"
	}
	return e.Since.UTC().Format("15:04 UTC")
}

// Text is the plain message: the title and the agent's cleaned words.
func (e Event) Text() string {
	t := e.Title()
	if b := Clean(e.Body, MaxBody); b != "" && e.Notice == "" {
		t += "\n" + b
	}
	return t
}

// ChatText is the message for the agent's chat: marked as an alert by its
// first words, with the agent's words cleaned.
func (e Event) ChatText() string {
	return "[alert] " + e.Text()
}

// Payload is the request body for a webhook of the given kind.
func (e Event) Payload(kind string) ([]byte, error) {
	title := e.Title()
	body := ""
	if e.Notice == "" {
		body = Clean(e.Body, MaxBody)
	}
	switch kind {
	case model.WebhookSlack:
		text := escapeSlack(title)
		if body != "" {
			text += "\n" + escapeSlack(body)
		}
		return json.Marshal(map[string]any{"text": text, "mrkdwn": false, "link_names": 0, "unfurl_links": false, "unfurl_media": false})
	case model.WebhookDiscord:
		text := escapeDiscord(title)
		if body != "" {
			text += "\n" + escapeDiscord(body)
		}
		if r := []rune(text); len(r) > 1900 {
			text = string(r[:1900])
		}
		return json.Marshal(map[string]any{"content": text, "username": "agentctl", "allowed_mentions": map[string]any{"parse": []string{}}})
	case model.WebhookGeneric:
		return json.Marshal(map[string]any{
			"source": "agentctl", "agent": Clean(e.Agent, 60), "level": levelWord(e.Level), "event": string(e.Act),
			"time": e.Time.UTC().Format(time.RFC3339), "text": e.Text(),
		})
	}
	return nil, fmt.Errorf("unknown webhook kind %q", kind)
}
