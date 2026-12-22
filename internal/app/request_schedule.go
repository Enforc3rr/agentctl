package app

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Enforc3rr/agentctl/internal/model"
)

// Reading a schedule out of a request (plan 0052). The code decides the
// value, from words that are in the request; the model may only point at a
// phrase, and a phrase that is not in the request is ignored. What cannot be
// read for sure is asked as one question with sensible choices.

// RequestSchedule is what ParseRequestSchedule found in a text.
type RequestSchedule struct {
	Schedule *model.Schedule // nil when none was found or it is unclear
	Phrase   string          // the words it came from
	Unclear  string          // set when a schedule is meant but cannot be read: why, in plain words
	Session  string          // "same" when the text clearly wants one continuing conversation, else ""
}

var (
	everyRe     = regexp.MustCompile(`\b(?:every|each|per)\s+(?:(\d+|one|two|three|four|five|six|ten|fifteen|twenty|thirty|forty|forty-five|sixty|ninety)\s*)?(seconds?|secs?|s|minutes?|mins?|m|hours?|hrs?|h|days?|d|weeks?)\b`)
	hourlyRe    = regexp.MustCompile(`\bhourly\b`)
	twicRe      = regexp.MustCompile(`\b(twice|two times|three times|[0-9]+ times)\s+(an?|per|each|every)\s+(hour|day|minute)\b`)
	dailyRe     = regexp.MustCompile(`\b(daily|every\s?day|each day|once a day|everyday)\b`)
	partRe      = regexp.MustCompile(`\b(?:every|each)\s+(?:(?:weekday|week day|working day)\s+)?(morning|afternoon|evening|night)\b`)
	atRe        = regexp.MustCompile(`\bat\s+(\d{1,2})(?::(\d{2}))?\s*(am|pm|a\.m\.|p\.m\.)?(?:\s|$|[,.;!?)])`)
	weekdayRe   = regexp.MustCompile(`\b(weekdays?|week days|working days|business days|weekends?)\b`)
	dayNameRe   = regexp.MustCompile(`\b(?:every|each|on)\s+((?:(?:mon|tues?|wednes|thurs?|fri|satur|sun)day?s?(?:\s*(?:,|and|&|or)\s*)?)+)`)
	dayWordRe   = regexp.MustCompile(`\b(mon|tues?|wednes|thurs?|fri|satur|sun)day?s?\b`)
	vagueRe     = regexp.MustCompile(`\b(regularly|periodically|repeatedly|continuously|constantly|at intervals|on a schedule|every so often|from time to time)\b`)
	sameSessRe  = regexp.MustCompile(`\b(same|one|single|continuing|continuous|ongoing|shared)\s+(session|conversation|chat|thread)\b|\bkeep (?:the )?(?:context|memory|history)\b|\bremember (?:what|the previous|previous|earlier|last)\b|\bcontinue (?:the|from the|where)\b`)
	freshSessRe = regexp.MustCompile(`\b(fresh|new|separate|clean)\s+(session|conversation|chat)\b`)
)

var numWords = map[string]int{"one": 1, "two": 2, "three": 3, "four": 4, "five": 5, "six": 6, "ten": 10, "fifteen": 15, "twenty": 20, "thirty": 30, "forty": 40, "forty-five": 45, "sixty": 60, "ninety": 90}

// ParseRequestSchedule reads how often a request wants its task to run.
func ParseRequestSchedule(text string) RequestSchedule {
	t := " " + strings.ToLower(strings.Join(strings.Fields(text), " ")) + " "
	var out RequestSchedule
	if sameSessRe.MatchString(t) && !freshSessRe.MatchString(t) {
		out.Session = model.SessionSame
	}
	var found []model.Schedule
	var phrases []string
	add := func(s model.Schedule, ph string) {
		for _, f := range found {
			if f.Every == s.Every && f.At == s.At && strings.Join(f.Days, ",") == strings.Join(s.Days, ",") {
				return
			}
		}
		found = append(found, s)
		phrases = append(phrases, strings.TrimSpace(ph))
	}
	// intervals
	for _, m := range everyRe.FindAllStringSubmatch(t, -1) {
		n := 1
		if m[1] != "" {
			if v, err := strconv.Atoi(m[1]); err == nil {
				n = v
			} else {
				n = numWords[m[1]]
			}
		}
		var d time.Duration
		unit := m[2]
		switch {
		case strings.HasPrefix(unit, "sec") || unit == "s":
			out.Unclear = fmt.Sprintf("%q is shorter than the shortest interval (1 minute)", strings.TrimSpace(m[0]))
			continue
		case strings.HasPrefix(unit, "min") || unit == "m":
			d = time.Duration(n) * time.Minute
		case strings.HasPrefix(unit, "h"):
			d = time.Duration(n) * time.Hour
		case strings.HasPrefix(unit, "w"):
			d = time.Duration(n) * 7 * 24 * time.Hour
		default: // days
			if m[1] == "" || n == 1 {
				continue // "every day" is the daily rule
			}
			d = time.Duration(n) * 24 * time.Hour
		}
		if m[1] == "" && strings.HasPrefix(unit, "w") {
			continue // "every week" has no time of day
		}
		if d < model.MinEvery || d > model.MaxEvery {
			out.Unclear = fmt.Sprintf("%q is outside what a schedule allows (1 minute to 7 days)", strings.TrimSpace(m[0]))
			continue
		}
		add(model.Schedule{Every: everyText(d)}, m[0])
	}
	if hourlyRe.MatchString(t) {
		add(model.Schedule{Every: "1h"}, "hourly")
	}
	if m := twicRe.FindString(t); m != "" {
		out.Unclear = fmt.Sprintf("%q does not say when exactly", strings.TrimSpace(m))
	}
	// times of day
	var days []string
	if m := weekdayRe.FindString(t); m != "" {
		if strings.HasPrefix(m, "weekend") {
			days, _ = model.ParseDays("weekends")
		} else {
			days, _ = model.ParseDays("weekdays")
		}
	}
	if m := dayNameRe.FindStringSubmatch(t); m != nil {
		var names []string
		for _, w := range dayWordRe.FindAllStringSubmatch(m[1], -1) {
			names = append(names, w[1])
		}
		if d, err := model.ParseDays(strings.Join(names, ",")); err == nil && len(d) > 0 {
			days = d
		}
	}
	at := ""
	atPhrase := ""
	if m := partRe.FindStringSubmatch(t); m != nil {
		at = map[string]string{"morning": "08:00", "afternoon": "14:00", "evening": "18:00", "night": "22:00"}[m[1]]
		atPhrase = m[0]
	}
	if m := atRe.FindStringSubmatch(t); m != nil {
		if hh, mm, ok := clock(m[1], m[2], m[3]); ok {
			at, atPhrase = fmt.Sprintf("%02d:%02d", hh, mm), m[0]
		}
	}
	switch {
	case at != "":
		add(model.Schedule{At: at, Days: days}, atPhrase)
	case dailyRe.MatchString(t) || len(days) > 0:
		if len(found) == 0 {
			out.Unclear = "it says daily but not at what time"
		}
	}
	switch len(found) {
	case 0:
		if out.Unclear == "" && vagueRe.MatchString(t) {
			out.Unclear = "it says to repeat but not how often"
		}
	case 1:
		s := found[0]
		out.Schedule, out.Phrase = &s, phrases[0]
		out.Unclear = ""
		if out.Session != "" {
			s.Session = out.Session
		}
	default:
		out.Unclear = "it names more than one timetable (" + strings.Join(phrases, " and ") + ")"
	}
	return out
}

func everyText(d time.Duration) string {
	switch {
	case d%(24*time.Hour) == 0:
		return fmt.Sprintf("%dd", int(d/(24*time.Hour)))
	case d%time.Hour == 0:
		return fmt.Sprintf("%dh", int(d/time.Hour))
	}
	return fmt.Sprintf("%dm", int(d/time.Minute))
}

// clock reads 9, 9:30, 9pm, 14:00.
func clock(h, m, ampm string) (int, int, bool) {
	hh, err := strconv.Atoi(h)
	if err != nil {
		return 0, 0, false
	}
	mm := 0
	if m != "" {
		if mm, err = strconv.Atoi(m); err != nil {
			return 0, 0, false
		}
	}
	switch strings.ReplaceAll(ampm, ".", "") {
	case "am":
		if hh < 1 || hh > 12 {
			return 0, 0, false
		}
		if hh == 12 {
			hh = 0
		}
	case "pm":
		if hh < 1 || hh > 12 {
			return 0, 0, false
		}
		if hh != 12 {
			hh += 12
		}
	default:
		if m == "" {
			return 0, 0, false // "at 9" alone is not a time of day
		}
	}
	if hh > 23 || mm > 59 {
		return 0, 0, false
	}
	return hh, mm, true
}

// scheduleChoices are the answers of the schedule question.
func scheduleChoices() []PlanOption {
	return []PlanOption{
		{Value: "every:5m", Label: "Every 5 minutes"},
		{Value: "every:15m", Label: "Every 15 minutes"},
		{Value: "every:1h", Label: "Every hour"},
		{Value: "at:08:00", Label: "Every day at 08:00"},
		{Value: "none", Label: "No schedule: run it when I ask", Hint: "on demand"},
	}
}

// scheduleFromChoice turns an answer of the schedule question into a schedule.
func scheduleFromChoice(v string) (*model.Schedule, bool) {
	switch {
	case v == "none":
		return nil, true
	case strings.HasPrefix(v, "every:"):
		return &model.Schedule{Every: strings.TrimPrefix(v, "every:")}, true
	case strings.HasPrefix(v, "at:"):
		return &model.Schedule{At: strings.TrimPrefix(v, "at:")}, true
	}
	return nil, false
}

var ongoingRe = regexp.MustCompile(`\b(monitor\w*|watch\w*|keep (?:on |an eye|checking|watching)\w*|keep an eye|check on|look after|every|each|daily|hourly|nightly|weekly|regularly|continuously|periodically|schedule\w*)\b`)

// AsksOngoingWork is whether the request wants work that goes on: the agent
// starts by default then.
func AsksOngoingWork(text string) bool {
	return ongoingRe.MatchString(strings.ToLower(text))
}

// SessionNote is the sentence the review shows with a schedule.
func SessionNote(s *model.Schedule) string {
	if s != nil && s.Session == model.SessionSame {
		return "one continuing session"
	}
	return "fresh session each run, with the last result"
}
