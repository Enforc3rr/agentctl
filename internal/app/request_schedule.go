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
	Guess    *model.Schedule // the plain reading, offered first when it asks
	Session  string          // "same" when the text clearly wants one continuing conversation, else ""
}

var (
	everyRe     = regexp.MustCompile(`\b(?:every|each)\s+(?:single\s+)?(?:(\d+|one|two|three|four|five|six|ten|fifteen|twenty|thirty|forty|forty-five|sixty|ninety)\s*)?(seconds?|secs?|s|minutes?|mins?|m|hours?|hrs?|h|days?|d|weeks?)\b`)
	hourlyRe    = regexp.MustCompile(`\bhourly\b`)
	twicRe      = regexp.MustCompile(`\b(?:(?:twice|two times|three times|[0-9]+ times)\s+(?:an?|per|each|every)\s+(?:hour|day|minute)|(?:twice|thrice)\s+(?:daily|weekly|hourly))\b`)
	dailyRe     = regexp.MustCompile(`\b(daily|every\s?day|once a day|everyday)\b`)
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

// ParseRequestSchedule reads how often a request wants its task to run. A
// reading is accepted only when the clause that holds the time phrase is fully
// understood: a negation near it, a second time, a limit (until, between,
// only ...), days given to an interval, or a time word that was not read all
// turn it into a question.
func ParseRequestSchedule(text string) RequestSchedule {
	t := " " + strings.ToLower(strings.Join(strings.Fields(strings.NewReplacer("\u2019", "'", "\u2018", "'").Replace(text)), " ")) + " "
	t = decimalRe.ReplaceAllString(t, "${1}_${2}")
	var out RequestSchedule
	if sameSessRe.MatchString(t) && !freshSessRe.MatchString(t) {
		out.Session = model.SessionSame
	}
	var found []model.Schedule
	var phrases, asks []string
	var guess *model.Schedule
	add := func(s model.Schedule, ph string) {
		for _, f := range found {
			if f.Every == s.Every && f.At == s.At && strings.Join(f.Days, ",") == strings.Join(s.Days, ",") {
				return
			}
		}
		found = append(found, s)
		phrases = append(phrases, strings.TrimSpace(ph))
	}
	var allDays []string
	if m := weekdayRe.FindString(t); m != "" {
		if strings.HasPrefix(m, "weekend") {
			allDays, _ = model.ParseDays("weekends")
		} else {
			allDays, _ = model.ParseDays("weekdays")
		}
	}
	if m := dayNameRe.FindStringSubmatch(t); m != nil {
		var names []string
		for _, w := range dayWordRe.FindAllStringSubmatch(m[1], -1) {
			names = append(names, w[1])
		}
		if d, err := model.ParseDays(strings.Join(names, ",")); err == nil && len(d) > 0 {
			allDays = d
		}
	}
	if m := dayRangeRe.FindStringSubmatch(t); m != nil {
		if d := expandDays(m[1], m[2]); len(d) > 0 {
			allDays = d
		}
	}
	for _, c := range clauseRe.Split(t, -1) {
		c = " " + strings.TrimSpace(c) + " "
		clauseSchedule(c, allDays, add, &asks, func(h model.Schedule) {
			if guess == nil {
				g := h
				g.Days = nil
				guess = &g
			}
		})
	}
	desc := false
	var real []string
	for _, a := range asks {
		if a == descMark {
			desc = true
		} else {
			real = append(real, a)
		}
	}
	asks = real
	if len(asks) == 0 && len(found) == 1 {
		if w := leftoverTime(t, phrases[0], found[0]); w != "" {
			asks = append(asks, fmt.Sprintf("%q is time wording the schedule cannot hold, besides %q", w, phrases[0]))
		}
	}
	if len(asks) == 0 && len(found) == 0 && !desc {
		if w := looseTime(t); w != "" {
			asks = append(asks, fmt.Sprintf("%q looks like a time, but not one I can read", w))
		}
	}
	if desc && len(asks) == 0 && len(found) == 0 && AsksOngoingWork(text) {
		asks = append(asks, "the time phrase describes something else (a job that runs on its own), not how often this agent should run")
	}
	if len(asks) == 0 && len(found) == 0 {
		switch {
		case dailyRe.MatchString(t) || len(allDays) > 0:
			asks = append(asks, "it says daily but not at what time")
		case vagueRe.MatchString(t):
			asks = append(asks, "it says to repeat but not how often")
		}
	}
	switch {
	case len(asks) > 0:
		out.Unclear = asks[0]
		out.Guess = guess
	case len(found) == 1:
		s := found[0]
		out.Schedule, out.Phrase = &s, phrases[0]
		if out.Session != "" {
			s.Session = out.Session
		}
	case len(found) > 1:
		out.Unclear = "it names more than one timetable (" + strings.Join(phrases, " and ") + ")"
	}
	return out
}

var (
	clauseRe   = regexp.MustCompile(`[,;.!?]|\bbut\b|\bthen\b|\bhowever\b`)
	negRe      = regexp.MustCompile(`\b(not|never|no|dont|don't|doesnt|doesn't|without|instead of|stop|cancel|cant|can't|wont|won't)\b`)
	limitRe    = regexp.MustCompile(`\b(until|till|between|except|unless|during|before|after|for the next|over the next|within|only on|once|one[- ]off|one time)\b`)
	onlyRe     = regexp.MustCompile(`\bonly\b`)
	leftoverRe = regexp.MustCompile(`\b\d{1,2}\s*(?:am|pm|a\.m\.|p\.m\.)|\b\d{1,2}:\d{2}\b|\bnoon\b|\bmidnight\b|\b(?:at|every)\s+\d`)
	ordinalRe  = regexp.MustCompile(`\b(?:every|each)\s+(?:other|alternate|alternating|second|third|fourth|2nd|3rd|4th)\b|\b(?:biweekly|bi-weekly|fortnightly|alternate days)\b`)
	longRe     = regexp.MustCompile(`\b(weekly|monthly|yearly|annually|every\s+(?:week|month|year)|twice a week)\b`)
	everyAnyRe = regexp.MustCompile(`\bevery\s+(?:(\d+)\s*)?([a-z]+)`)
)

var onceRe = regexp.MustCompile(`\b(?:once|one[- ]off|one time)\b`)

var (
	halfRe      = regexp.MustCompile(`\bevery\s+(?:half(?:\s+an?)?\s+hour|a\s+half\s+hour|quarter(?:\s+of\s+an?)?\s+hour|quarter[- ]hour|hour\s+and\s+a\s+half|an\s+hour\s+and\s+a\s+half|1_5\s*(?:hours?|hrs?|h)|one\s+and\s+a\s+half\s+hours?)\b`)
	atWordRe    = regexp.MustCompile(`\b(?:at|every)\s+(noon|midnight)\b`)
	nightlyRe   = regexp.MustCompile(`\bnightly\b`)
	bareClockRe = regexp.MustCompile(`(?:^|[^\d:.])(\d{1,2})(?::(\d{2}))?\s*(am|pm|a\.m\.|p\.m\.)?(?:\s|$|[,.;!?)])`)
	dayRangeRe  = regexp.MustCompile(`\b(mon|tue|wed|thu|fri|sat|sun)[a-z]*\s*(?:-|to|through|thru|till)\s*(mon|tue|wed|thu|fri|sat|sun)[a-z]*\b`)
)

var decimalRe = regexp.MustCompile(`(\d)\.(\d)`)

var (
	rangeBeforeRe = regexp.MustCompile(`\b(?:for|of|in|per|every|over)\s*$`)
	intervalRe    = regexp.MustCompile(`\b(\d+)\s*[- ]?(minutes?|mins?|hours?|hrs?)\s*[- ]?(?:interval|gap)\b`)
)

var dayOrder = []string{"mon", "tue", "wed", "thu", "fri", "sat", "sun"}

// expandDays is the days from one to another, wrapping over the week end.
func expandDays(a, b string) []string {
	i, j := -1, -1
	for k, d := range dayOrder {
		if d == a {
			i = k
		}
		if d == b {
			j = k
		}
	}
	if i < 0 || j < 0 {
		return nil
	}
	var out []string
	for k := i; ; k = (k + 1) % 7 {
		out = append(out, dayOrder[k])
		if k == j {
			break
		}
	}
	return out
}

var timeUnits = []string{"minute", "minutes", "hour", "hours", "day", "days", "week", "weeks", "second", "seconds"}

func lev(a, b string) int {
	p := make([]int, len(b)+1)
	for j := range p {
		p[j] = j
	}
	for i := 1; i <= len(a); i++ {
		prev := p[0]
		p[0] = i
		for j := 1; j <= len(b); j++ {
			cur := p[j]
			c := 1
			if a[i-1] == b[j-1] {
				c = 0
			}
			p[j] = min(p[j]+1, p[j-1]+1, prev+c)
			prev = cur
		}
	}
	return p[len(b)]
}

// nearWords reports whether re matches within n words before or after the span.
func nearWords(re *regexp.Regexp, c string, start, end, before, after int) bool {
	pre, post := c[:start], c[end:]
	if re == negRe { // a negation does not cross "and": "don't touch it and check every 5 minutes"
		if i := strings.LastIndex(pre, " and "); i >= 0 {
			pre = pre[i+5:]
		}
		if i := strings.Index(post, " and "); i >= 0 {
			post = post[:i]
		}
	}
	b := strings.Fields(pre)
	if len(b) > before {
		b = b[len(b)-before:]
	}
	a := strings.Fields(post)
	if len(a) > after {
		a = a[:after]
	}
	return re.MatchString(" "+strings.Join(b, " ")+" ") || re.MatchString(" "+strings.Join(a, " ")+" ")
}

// clauseSchedule reads the schedule of one clause. It adds what it reads and
// records a reason when the clause is not fully understood.
func clauseSchedule(c string, allDays []string, add func(model.Schedule, string), asks *[]string, note func(model.Schedule)) {
	type hit struct {
		s          model.Schedule
		ph         string
		start, end int
		interval   bool
	}
	var hits []hit
	c = harmlessRe[len(harmlessRe)-2].ReplaceAllString(c, " ")
	c = harmlessRe[len(harmlessRe)-1].ReplaceAllString(c, " ")
	ask := func(f string, a ...any) { *asks = append(*asks, fmt.Sprintf(f, a...)) }
	for _, m := range everyRe.FindAllStringSubmatchIndex(c, -1) {
		sub := func(i int) string {
			if m[2*i] < 0 {
				return ""
			}
			return c[m[2*i]:m[2*i+1]]
		}
		ph := strings.TrimSpace(c[m[0]:m[1]])
		n := 1
		if v := sub(1); v != "" {
			if x, err := strconv.Atoi(v); err == nil {
				n = x
			} else {
				n = numWords[v]
			}
		}
		unit := sub(2)
		if sub(1) == "" && strings.HasPrefix(ph, "each") && rangeBeforeRe.MatchString(lastWords(c[:m[0]], 1)) {
			continue // "for each hour" is a range, not a schedule
		}
		var d time.Duration
		switch {
		case strings.HasPrefix(unit, "sec") || unit == "s":
			if sub(1) == "" && regexp.MustCompile(`^\s+(day|hour|minute|week)`).MatchString(c[m[1]:]) {
				continue // "every second day": the ordinal rule asks
			}
			ask("%q is shorter than the shortest interval (1 minute)", ph)
			continue
		case strings.HasPrefix(unit, "min") || unit == "m":
			d = time.Duration(n) * time.Minute
		case strings.HasPrefix(unit, "h"):
			d = time.Duration(n) * time.Hour
		case strings.HasPrefix(unit, "w"):
			if sub(1) == "" {
				continue // "every week": the long-period rule asks
			}
			d = time.Duration(n) * 7 * 24 * time.Hour
		default:
			if sub(1) == "" || n == 1 {
				continue // "every day" is the daily rule
			}
			d = time.Duration(n) * 24 * time.Hour
		}
		if d < model.MinEvery || d > model.MaxEvery {
			ask("%q is outside what a schedule allows (1 minute to 7 days)", ph)
			continue
		}
		hits = append(hits, hit{model.Schedule{Every: everyText(d)}, ph, m[0], m[1], true})
	}
	for _, m := range halfRe.FindAllStringSubmatchIndex(c, -1) {
		d := 30 * time.Minute
		switch {
		case strings.Contains(c[m[0]:m[1]], "quarter"):
			d = 15 * time.Minute
		case strings.Contains(c[m[0]:m[1]], "and a half") || strings.Contains(c[m[0]:m[1]], "1_5") || strings.Contains(c[m[0]:m[1]], "one and"):
			d = 90 * time.Minute
		}
		// the plain "every hour" inside "every hour and a half" is not a second reading
		for i := 0; i < len(hits); i++ {
			if hits[i].start == m[0] {
				hits = append(hits[:i], hits[i+1:]...)
				i--
			}
		}
		hits = append(hits, hit{model.Schedule{Every: everyText(d)}, strings.TrimSpace(c[m[0]:m[1]]), m[0], m[1], true})
	}
	for _, m := range intervalRe.FindAllStringSubmatchIndex(c, -1) {
		n, _ := strconv.Atoi(c[m[2]:m[3]])
		unit := c[m[4]:m[5]]
		d := time.Duration(n) * time.Minute
		if strings.HasPrefix(unit, "h") {
			d = time.Duration(n) * time.Hour
		}
		if d >= model.MinEvery && d <= model.MaxEvery {
			hits = append(hits, hit{model.Schedule{Every: everyText(d)}, strings.TrimSpace(c[m[0]:m[1]]), m[0], m[1], true})
		}
	}
	if m := hourlyRe.FindStringIndex(c); m != nil {
		hits = append(hits, hit{model.Schedule{Every: "1h"}, "hourly", m[0], m[1], true})
	}
	var atHits int
	for _, m := range atRe.FindAllStringSubmatchIndex(c, -1) {
		g := func(i int) string {
			if m[2*i] < 0 {
				return ""
			}
			return c[m[2*i]:m[2*i+1]]
		}
		if hh, mm, ok := clock(g(1), g(2), g(3)); ok {
			atHits++
			hits = append(hits, hit{model.Schedule{At: fmt.Sprintf("%02d:%02d", hh, mm), Days: allDays}, strings.TrimSpace(g(0)), m[0], m[1], false})
		}
	}
	for _, m := range atWordRe.FindAllStringSubmatchIndex(c, -1) {
		at := map[string]string{"noon": "12:00", "midnight": "00:00"}[c[m[2]:m[3]]]
		atHits++
		hits = append(hits, hit{model.Schedule{At: at, Days: allDays}, strings.TrimSpace(c[m[0]:m[1]]), m[0], m[1], false})
	}
	if m := nightlyRe.FindStringIndex(c); m != nil && atHits == 0 {
		atHits++
		hits = append(hits, hit{model.Schedule{At: "22:00", Days: allDays}, "nightly", m[0], m[1], false})
	}
	if atHits == 0 || len(hits) > 0 {
		for _, m := range bareClockRe.FindAllStringSubmatchIndex(c, -1) {
			overlap := false
			for _, h := range hits {
				if !h.interval && m[0] >= h.start && m[0] < h.end {
					overlap = true
				}
			}
			if overlap {
				continue
			}
			g := func(i int) string {
				if m[2*i] < 0 {
					return ""
				}
				return c[m[2*i]:m[2*i+1]]
			}
			if hh, mm, ok := clock(g(1), g(2), g(3)); ok && (g(3) != "" || g(2) != "") {
				atHits++
				hits = append(hits, hit{model.Schedule{At: fmt.Sprintf("%02d:%02d", hh, mm), Days: allDays}, strings.TrimSpace(g(0)), m[0], m[1], false})
			}
		}
	}
	if m := partRe.FindStringSubmatchIndex(c); m != nil && atHits == 0 {
		at := map[string]string{"morning": "08:00", "afternoon": "14:00", "evening": "18:00", "night": "22:00"}[c[m[2]:m[3]]]
		atHits++
		hits = append(hits, hit{model.Schedule{At: at, Days: allDays}, strings.TrimSpace(c[m[0]:m[1]]), m[0], m[1], false})
	}
	if m := twicRe.FindStringIndex(c); m != nil {
		ask("%q does not say when exactly", strings.TrimSpace(c[m[0]:m[1]]))
	}
	if m := ordinalRe.FindString(c); m != "" {
		ask("%q is not a schedule this tool can store", strings.TrimSpace(m))
	}
	for _, m := range atRe.FindAllStringSubmatch(c, -1) {
		if _, _, ok := clock(m[1], m[2], m[3]); !ok {
			ask("%q is not a time of day I can read", strings.TrimSpace(m[0]))
		}
	}
	if atHits == 0 && !onceRe.MatchString(c) {
		if m := longRe.FindString(c); m != "" {
			ask("%q is longer than a schedule can say without a time of day", strings.TrimSpace(m))
		}
	}
	// "every" followed by a word that is not a unit: a typo or something odd
	for _, m := range everyAnyRe.FindAllStringSubmatch(c, -1) {
		w := m[2]
		if len(w) < 3 || okEveryWord[w] || strings.HasPrefix(w, "weekday") {
			continue
		}
		bad := m[1] != ""
		for _, u := range timeUnits {
			if len(w) >= 4 && lev(w, u) <= 2 {
				bad = true
			}
		}
		if bad {
			ask("%q is not a time I can read", strings.TrimSpace(m[0]))
		}
	}
	if len(hits) == 0 {
		return
	}
	blank := []byte(c)
	for _, h := range hits {
		for i := h.start; i < h.end; i++ {
			blank[i] = ' '
		}
	}
	if m := leftoverRe.FindString(string(blank)); m != "" {
		ask("%q has a second time (%s) that the schedule cannot hold", strings.TrimSpace(c), strings.TrimSpace(m))
	}
	if atHits > 1 {
		ask("it names more than one time of day")
	}
	for _, h := range hits {
		note(h.s)
		if pre := c[:h.start]; descRe.MatchString(lastWords(pre, 8)) {
			*asks = append(*asks, descMark)
			continue
		} else if forEveryRe.MatchString(strings.Join(strings.Fields(lastWords(pre, 2)+" "+c[h.start:min(len(c), h.start+6)]), " ")) {
			ask("%q sits inside a condition, not a timetable", h.ph)
		}
		if nearWords(negRe, c, h.start, h.end, 5, 2) {
			ask("%q comes with a negation", h.ph)
		}
		if nearWords(limitRe, c, h.start, h.end, 6, 6) || nearWords(onlyRe, c, h.start, h.end, 2, 2) {
			ask("%q comes with a limit (until, between, only ...) that a schedule cannot hold yet", h.ph)
		}
		if h.interval && (weekdayRe.MatchString(c) || dayNameRe.MatchString(c) || dayRangeRe.MatchString(c)) {
			ask("%q limited to some days is not supported yet", h.ph)
		}
		if realAsks(*asks) == 0 {
			add(h.s, h.ph)
		}
	}
}

var okEveryWord = map[string]bool{"day": true, "days": true, "morning": true, "afternoon": true, "evening": true, "night": true,
	"minute": true, "minutes": true, "hour": true, "hours": true, "week": true, "weeks": true, "month": true, "year": true,
	"monday": true, "tuesday": true, "wednesday": true, "thursday": true, "friday": true, "saturday": true, "sunday": true,
	"mon": true, "tue": true, "tues": true, "wed": true, "thu": true, "thur": true, "thurs": true, "fri": true, "sat": true, "sun": true,
	"second": true, "seconds": true, "other": true, "alternate": true, "weekday": true, "min": true, "mins": true, "hr": true, "hrs": true, "sec": true, "secs": true, "time": true, "one": true, "two": true, "three": true, "four": true, "five": true, "six": true, "ten": true, "fifteen": true, "twenty": true, "thirty": true, "forty": true, "sixty": true, "ninety": true}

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

// scheduleChoicesFor puts the plain reading first, then "no schedule", then the usual ones.
func scheduleChoicesFor(g *model.Schedule) []PlanOption {
	base := scheduleChoices()
	if g == nil {
		return base
	}
	v, label := "every:"+g.Every, "Every "+g.Every+", all the time"
	if g.At != "" {
		v, label = "at:"+g.At, "Every day at "+g.At
	}
	out := []PlanOption{{Value: v, Label: label}, base[len(base)-1]}
	for _, o := range base[:len(base)-1] {
		if o.Value != v {
			out = append(out, o)
		}
	}
	return out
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

var ongoingRe = regexp.MustCompile(`(?:^|[^a-z])(?:monitor|monitors|monitoring|watch|watches|watching|babysit|track|tracking|keep (?:an eye on|watching|checking|monitoring|track of)|check on|looks? after)\s+(?:(?:my|the|our|all|these|those|every|each|any|over)\s+)*[a-z0-9]`)

var notOngoingRe = regexp.MustCompile(`\b(?:write|create|build|make|implement|develop|code|fix|debug|review)\s+(?:me\s+)?(?:a|an|the|my)?\s*(?:\w+\s+)?(?:script|program|tool|function|app|bot|service|code|class|bug|cron|dashboard|page|site|website|ui)\b`)

// AsksOngoingWork is whether the request clearly gives ongoing work: a verb
// with an object ("keep watching my VMs", "monitor the servers"). A noun
// ("a monitor for my desk", "the daily report") is not, and neither is a
// request to write a script that does it.
func AsksOngoingWork(text string) bool {
	low := strings.ToLower(text)
	if notOngoingRe.MatchString(low) {
		return false
	}
	for _, m := range ongoingRe.FindAllStringIndex(low, -1) {
		pre := strings.Fields(low[:m[0]+1])
		if n := len(pre); n > 0 {
			switch pre[n-1] {
			case "a", "an", "the", "my", "your", "our", "new", "this", "that", "of", "to", "second", "external":
				if pre[n-1] != "to" {
					continue
				}
			}
		}
		return true
	}
	return false
}

// SessionNote is the sentence the review shows with a schedule.
func SessionNote(s *model.Schedule) string {
	if s != nil && s.Session == model.SessionSame {
		return "one continuing session"
	}
	return "fresh session each run, with the last result"
}

const descMark = "\x00describes"

var (
	descRe     = regexp.MustCompile(`\b(?:runs|running|fires|executes|happens|refreshes|restarts|triggers|syncs|is scheduled|are scheduled)\b`)
	forEveryRe = regexp.MustCompile(`\bfor every\b`)
	// a look-back or a duration inside a condition says nothing about the timetable
	harmlessRe = []*regexp.Regexp{
		regexp.MustCompile(`\b(?:in |over |during |for |within )?the\s+(?:last|past|previous|prior)\s+(?:\d+\s*)?(?:seconds?|secs?|minutes?|mins?|hours?|hrs?|days?|weeks?|months?)\b`),
		regexp.MustCompile(`\b(?:last|past|previous)\s+\d+\s*(?:seconds?|secs?|minutes?|mins?|hours?|hrs?|days?|weeks?|months?)\b`),
		regexp.MustCompile(`\b(?:older|newer|more|less|longer|shorter) than\s+\d+\s*(?:seconds?|secs?|minutes?|mins?|hours?|hrs?|days?|weeks?)\b`),
		regexp.MustCompile(`\b(?:if|when|whenever|while|unless)\b[^,.;]*?\bfor\s+(?:\d+\s*)?(?:seconds?|secs?|minutes?|mins?|hours?|hrs?|days?|weeks?)\b`),
		regexp.MustCompile(`\b(?:for each|per|a|an)\s+(?:minute|hour|day|week|second)\b`),
		regexp.MustCompile(`\bafter\s+\d+\s+(?:failures?|errors?|retries|attempts?|tries|times|alerts?|misses)\b`),
		regexp.MustCompile(`\btime ?-?outs?\s+(?:of\s+)?\d+\s*(?:seconds?|secs?|minutes?|mins?|s|m)\b`),
	}
	timeWordRe = regexp.MustCompile(`\b\d+(?:\.\d+)?\s*(?:-|to)?\s*(?:\d+\s*)?(?:seconds?|secs?|minutes?|mins?|hours?|hrs?|days?|weeks?|months?)\b|\b(?:morning|afternoon|evening|night|nights|noon|midnight|tonight|tomorrow|today|yesterday|weekdays?|weekends?|week days|working days|business days|office hours|business hours|working hours|lunch|monday|tuesday|wednesday|thursday|friday|saturday|sunday|mon|tues?|wed|thurs?|fri|until|till|except|only|during|starting|start from|then stop|next|after|before|between|once|twice|thrice|daily|hourly|nightly|weekly|monthly|gap|interval|utc|gmt|ist|pst|est|cet|timezone|time zone|half|couple|months?|years?|yearly|annually|first day|last day|first of|last of|holidays?|skip|skipping|excluded?|excluding|pause|paused|slower|faster|alternate|roz|rozana|subah|shaam|baje|raat)\b|\bfrom\s+\d|\b(?:and|or|&)\s+(?:am|pm)\b|\b(?:when|while|whenever)\b[^,.;]*?\b(?:open|closed|awake|working|busy|idle|online|offline|trading)\b|\bat\s+\d`)
	looseRe    = regexp.MustCompile(`\b(?:roz|rozana|subah|shaam|baje|raat)\b|\bev(?:ry|ey|rey|erey|eyr)\s+\d|\bevery\d|\bper\s+\d|\b(?:kazda|kazdy|chaque|cada|ogni|jeden|jede[rsmn]?)\s+\d|\bin\s+\d+\s*(?:seconds?|secs?|minutes?|mins?|hours?|hrs?|days?)\b|\b\d+\s*(?:minutes?|mins?|hours?|hrs?|days?)\s+from now\b|\bwait\s+\d|\b(?:every|each|har)\s+(?:\S+\s+){0,1}?(?:\d|half|couple|few|other|alternate|second|third|hour|minute|min|day|week|month|morning|night|evening|afternoon|weekday|monday|tuesday|wednesday|thursday|friday|saturday|sunday)|\b(?:gap|interval|hourly|daily|nightly|weekly|monthly|fortnightly|twice|thrice)\b|\b\d+\s*(?:mins?|minutes?|hours?|hrs?)\s+(?:gap|interval|apart)\b`)
)

func lastWords(s string, n int) string {
	w := strings.Fields(s)
	if len(w) > n {
		w = w[len(w)-n:]
	}
	return " " + strings.Join(w, " ") + " "
}

func stripHarmless(t string) string {
	for _, re := range harmlessRe {
		t = re.ReplaceAllString(t, " ")
	}
	return t
}

// leftoverTime is the first time word left once the one accepted phrase (and
// its day words) is taken out of the whole request; "" when nothing is left.
func leftoverTime(t, phrase string, s model.Schedule) string {
	r := strings.Replace(t, phrase, " ", 1)
	if s.At != "" {
		for _, re := range []*regexp.Regexp{dailyRe, weekdayRe, dayNameRe, dayRangeRe, partRe, atRe, atWordRe, nightlyRe, bareClockRe} {
			r = re.ReplaceAllString(r, " ")
		}
	}
	r = stripHarmless(r)
	if w := timeWordRe.FindString(r); w != "" {
		return strings.TrimSpace(w)
	}
	return strings.TrimSpace(looseRe.FindString(r))
}

// looseTime is a frequency-like phrase when no schedule was accepted.
func looseTime(t string) string {
	if onceRe.MatchString(t) {
		return ""
	}
	r := stripHarmless(t)
	return strings.TrimSpace(looseRe.FindString(r))
}

func realAsks(a []string) int {
	n := 0
	for _, x := range a {
		if x != descMark {
			n++
		}
	}
	return n
}

// ScheduleWords says a schedule in plain words, so nothing is left to guess:
// "every 5 minutes, all day, every day", "every weekday at 08:00".
func ScheduleWords(s *model.Schedule) string {
	if s == nil {
		return "on demand"
	}
	out := ""
	if s.Every != "" {
		d, err := model.ParseEvery(s.Every)
		if err != nil {
			return "every " + s.Every
		}
		n, unit := int(d/time.Minute), "minute"
		switch {
		case d%(24*time.Hour) == 0:
			n, unit = int(d/(24*time.Hour)), "day"
		case d%time.Hour == 0:
			n, unit = int(d/time.Hour), "hour"
		}
		if n == 1 {
			out = "every " + unit
		} else {
			out = fmt.Sprintf("every %d %ss", n, unit)
		}
		if unit != "day" {
			out += ", all day, every day"
		}
	} else {
		days := "every day"
		switch strings.Join(s.Days, ",") {
		case "":
		case "mon,tue,wed,thu,fri":
			days = "every weekday"
		case "sat,sun":
			days = "every weekend day"
		default:
			days = "every " + strings.Join(s.Days, ", ")
		}
		out = days + " at " + s.At
	}
	if s.Paused {
		out += " (paused)"
	}
	return out
}
