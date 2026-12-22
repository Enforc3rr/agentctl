package app

import (
	"regexp"
	"strings"

	"github.com/Enforc3rr/agentctl/internal/model"
)

// TakeOverIntent reads a request typed in the assistant panel. It says
// whether the request clearly asks for a new agent to take over from an
// existing one, and which agents it names. It never guesses: a sentence that
// only mentions restarting, replacing something else, or a condition ("if it
// crashed") is not a take-over request.
type TakeOverIntent struct {
	Asked  bool           // the request is a take-over request
	Agents []*model.Agent // the take-over-able agents it names (exactly one: go on; none or several: ask)
}

var (
	toConditional = regexp.MustCompile(`\b(if|when|whenever|unless|in case|every time|each time|should)\b`)
	// "a new agent that takes over from X", "take over from X"
	toTakeOver = regexp.MustCompile(`\btakes? over from\b|\bnew agent (?:that |which |to )?(?:takes?|will take) over\b|\bagent (?:that |which |to )takes? over (?:for|from)\b`)
	// "replace X with a new agent"
	toReplace = regexp.MustCompile(`\breplace\s+(?:the\s+)?(?:agent\s+)?([a-z0-9_.-]+)\s+with\s+(?:a\s+|an\s+)?(?:new|fresh|another)\b`)
	// "X crashed, start a new one ..."
	toDown  = regexp.MustCompile(`\b(?:crashed|is down|went down|died|is dead|broke|is broken|stopped working|is stuck)\b`)
	toStart = regexp.MustCompile(`\b(?:start|create|make|launch|spin up|set up)\s+(?:a\s+|an\s+)?(?:new|fresh|replacement)\s+(?:one|agent)\b`)
	toKeeps = regexp.MustCompile(`\b(?:its|the same|same|old)\s+(?:role|roles|transcripts?|schedule|instructions)\b|\btake over\b|\breplace\b`)
)

func mentions(text, name string) bool {
	re := regexp.MustCompile(`(?:^|[^a-z0-9_.-])` + regexp.QuoteMeta(strings.ToLower(name)) + `(?:$|[^a-z0-9_.-])`)
	return re.MatchString(text)
}

// ReadTakeOverIntent classifies text against the workspace's agents.
func ReadTakeOverIntent(st *model.State, text string) TakeOverIntent {
	t := " " + strings.ToLower(strings.TrimSpace(text)) + " "
	var in TakeOverIntent
	if len(t) > 600 || toConditional.MatchString(t) {
		return in
	}
	m := toReplace.FindStringSubmatch(t)
	switch {
	case toTakeOver.MatchString(t):
		in.Asked = true
	case m != nil:
		in.Asked = true
	case toDown.MatchString(t) && toStart.MatchString(t) && toKeeps.MatchString(t):
		in.Asked = true
	}
	if !in.Asked {
		return in
	}
	for _, ag := range st.Agents {
		if CanTakeOver(ag) && mentions(t, ag.Name) {
			in.Agents = append(in.Agents, ag)
		}
	}
	if m != nil && len(in.Agents) == 0 {
		// "replace backups with a new agent" names something that is not an agent
		// of this workspace: that is not a take-over request
		if !toDown.MatchString(t) {
			in.Asked = false
			return in
		}
	}
	// the "down" form needs a named agent; without one it is not clear enough
	if len(in.Agents) == 0 && !toTakeOver.MatchString(t) && m == nil {
		in.Asked = false
	}
	return in
}
