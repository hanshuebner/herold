package protoadmin

import (
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	// The tz parameter must resolve on hosts without a zone database.
	_ "time/tzdata"

	"github.com/hanshuebner/herold/internal/spamlog"
	"github.com/hanshuebner/herold/internal/store"
)

// The spam statistics and log (REQ-ADM-330..332) read the spam log. Both
// endpoints need an administrator; a domain-scoped operator sees the
// records with a recipient in a managed domain, only those recipients,
// and no subject lines (REQ-ADM-307, REQ-ADM-306). Days are calendar days
// of the time zone named by the tz parameter, UTC without one; a window of
// N days is today and the N-1 days before it.

const (
	spamLogDefaultLimit = 50
	spamLogMaxLimit     = 500
	spamStatsTop        = 10
	spamDateLayout      = "2006-01-02"
)

type spamDayCounts struct {
	Classified    int `json:"classified"`
	Refused       int `json:"refused"`
	Junk          int `json:"junk"`
	Delivered     int `json:"delivered"`
	DeliveredSpam int `json:"delivered_spam"`
	Forwarded     int `json:"forwarded"`
	Discarded     int `json:"discarded"`
	NotClassified int `json:"not_classified"`
}

func (c *spamDayCounts) add(o store.SpamOutcome, n int) {
	c.Classified += n
	switch o {
	case store.SpamOutcomeRefused:
		c.Refused += n
	case store.SpamOutcomeJunk:
		c.Junk += n
	case store.SpamOutcomeDelivered:
		c.Delivered += n
	case store.SpamOutcomeDeliveredSpam:
		c.DeliveredSpam += n
	case store.SpamOutcomeForwarded:
		c.Forwarded += n
	case store.SpamOutcomeDiscarded:
		c.Discarded += n
	case store.SpamOutcomeNotClassified:
		c.NotClassified += n
	}
}

type spamDayDTO struct {
	Date string `json:"date"`
	spamDayCounts
}

type spamDomainCountDTO struct {
	Domain string `json:"domain"`
	Count  int    `json:"count"`
}

type spamRecipientCountDTO struct {
	Address string `json:"address"`
	Count   int    `json:"count"`
}

type spamScoreCountDTO struct {
	Score float64 `json:"score"`
	Count int     `json:"count"`
}

type spamStatsDTO struct {
	Days              int                     `json:"days"`
	Timezone          string                  `json:"timezone"`
	Since             string                  `json:"since"`
	RecordingSince    *string                 `json:"recording_since"`
	RetentionDays     int                     `json:"retention_days"`
	Totals            spamDayCounts           `json:"totals"`
	RefusedShare      float64                 `json:"refused_share"`
	PerDay            []spamDayDTO            `json:"per_day"`
	TopSenderDomains  []spamDomainCountDTO    `json:"top_sender_domains"`
	TopRecipients     []spamRecipientCountDTO `json:"top_recipients"`
	ScoreDistribution []spamScoreCountDTO     `json:"score_distribution"`
}

type spamLogItemDTO struct {
	ID               string   `json:"id"`
	At               string   `json:"at"`
	Source           string   `json:"source"`
	Verdict          string   `json:"verdict"`
	Score            *float64 `json:"score"`
	Outcome          string   `json:"outcome"`
	Reason           string   `json:"reason"`
	DeliveryOverride string   `json:"delivery_override,omitempty"`
	DeliveryCause    string   `json:"delivery_cause,omitempty"`
	Sender           string   `json:"sender"`
	SenderDomain     string   `json:"sender_domain"`
	Recipients       []string `json:"recipients"`
	Subject          string   `json:"subject"`
	MessageID        string   `json:"message_id"`
}

type spamLogPageDTO struct {
	Items []spamLogItemDTO `json:"items"`
	Next  *string          `json:"next"`
}

// spamLogAccess authorises the caller and returns the domain restriction:
// nil for a super-admin, otherwise the managed domains (possibly empty,
// which matches nothing).
func (s *Server) spamLogAccess(w http.ResponseWriter, r *http.Request) ([]string, bool) {
	caller, _ := principalFrom(r.Context())
	if !requireAdmin(w, r, caller) {
		return nil, false
	}
	scope := ResolveOperatorScope(r.Context(), s.store.Meta(), caller)
	if scope.SuperAdmin {
		return nil, true
	}
	if scope.Domains == nil {
		return []string{}, true
	}
	return scope.Domains, true
}

// spamWindow parses the days and tz parameters. days is 0 when absent and
// def is 0.
func (s *Server) spamWindow(w http.ResponseWriter, r *http.Request, def int) (days int, loc *time.Location, since time.Time, ok bool) {
	q := r.URL.Query()
	days = def
	if raw := q.Get("days"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || (n != 7 && n != 30) {
			writeProblem(w, r, http.StatusBadRequest, "invalid_param", "days must be 7 or 30", raw)
			return 0, nil, time.Time{}, false
		}
		days = n
	}
	loc = time.UTC
	if raw := q.Get("tz"); raw != "" {
		l, err := time.LoadLocation(raw)
		if err != nil || raw == "Local" {
			writeProblem(w, r, http.StatusBadRequest, "invalid_param", "tz must be an IANA time zone name", raw)
			return 0, nil, time.Time{}, false
		}
		loc = l
	}
	if days > 0 {
		y, m, d := s.clk.Now().In(loc).Date()
		since = time.Date(y, m, d-(days-1), 0, 0, 0, 0, loc)
	}
	return days, loc, since, true
}

func (s *Server) spamLogRetentionDays() int {
	if s.opts.SpamLogRetentionDays > 0 {
		return s.opts.SpamLogRetentionDays
	}
	return spamlog.DefaultRetentionDays
}

// handleSpamLogStats serves GET /api/v1/admin/spam-log/stats.
//
// Query parameters: days (7 or 30, default 30), tz.
func (s *Server) handleSpamLogStats(w http.ResponseWriter, r *http.Request) {
	domains, ok := s.spamLogAccess(w, r)
	if !ok {
		return
	}
	days, loc, since, ok := s.spamWindow(w, r, 30)
	if !ok {
		return
	}
	st, err := s.store.Meta().SpamLogStats(r.Context(), store.SpamStatsFilter{
		Since:   since,
		Domains: domains,
		Top:     spamStatsTop,
	})
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}

	out := spamStatsDTO{
		Days:              days,
		Timezone:          loc.String(),
		Since:             since.Format(time.RFC3339),
		RetentionDays:     s.spamLogRetentionDays(),
		PerDay:            make([]spamDayDTO, days),
		TopSenderDomains:  []spamDomainCountDTO{},
		TopRecipients:     []spamRecipientCountDTO{},
		ScoreDistribution: []spamScoreCountDTO{},
	}
	if !st.Oldest.IsZero() {
		oldest := st.Oldest.In(loc).Format(time.RFC3339)
		out.RecordingSince = &oldest
	}
	dayIndex := make(map[string]int, days)
	for i := range out.PerDay {
		// Noon exists on every calendar day, whatever the zone's
		// daylight-saving transitions.
		y, m, d := since.Date()
		date := time.Date(y, m, d+i, 12, 0, 0, 0, loc).Format(spamDateLayout)
		out.PerDay[i].Date = date
		dayIndex[date] = i
	}
	for _, b := range st.Buckets {
		i, ok := dayIndex[b.Start.In(loc).Format(spamDateLayout)]
		if !ok {
			continue
		}
		out.PerDay[i].add(b.Outcome, b.Count)
		out.Totals.add(b.Outcome, b.Count)
	}
	if out.Totals.Classified > 0 {
		out.RefusedShare = float64(out.Totals.Refused) / float64(out.Totals.Classified)
	}
	for _, c := range st.TopSenderDomains {
		out.TopSenderDomains = append(out.TopSenderDomains, spamDomainCountDTO{Domain: c.Name, Count: c.Count})
	}
	for _, c := range st.TopRecipients {
		out.TopRecipients = append(out.TopRecipients, spamRecipientCountDTO{Address: c.Name, Count: c.Count})
	}
	// The distribution covers every hundredth from the lowest to the
	// highest observed score, empty ones included.
	if len(st.Scores) > 0 {
		counts := map[int]int{}
		lo, hi := st.Scores[0].Hundredths, st.Scores[0].Hundredths
		for _, c := range st.Scores {
			counts[c.Hundredths] += c.Count
			lo, hi = min(lo, c.Hundredths), max(hi, c.Hundredths)
		}
		for h := lo; h <= hi; h++ {
			out.ScoreDistribution = append(out.ScoreDistribution,
				spamScoreCountDTO{Score: float64(h) / 100, Count: counts[h]})
		}
	}

	writeJSON(w, http.StatusOK, out)
}

// handleSpamLog serves GET /api/v1/admin/spam-log.
//
// Query parameters: outcome, verdict, sender_domain, recipient (an
// address or "@domain"), days (7 or 30; absent lists every retained
// record), tz, limit (default 50, max 500), cursor (the previous page's
// "next").
func (s *Server) handleSpamLog(w http.ResponseWriter, r *http.Request) {
	domains, ok := s.spamLogAccess(w, r)
	if !ok {
		return
	}
	_, _, since, ok := s.spamWindow(w, r, 0)
	if !ok {
		return
	}
	q := r.URL.Query()
	f := store.SpamLogFilter{
		Domains:      domains,
		Outcome:      store.SpamOutcome(q.Get("outcome")),
		Verdict:      q.Get("verdict"),
		SenderDomain: strings.ToLower(strings.TrimSpace(q.Get("sender_domain"))),
		Recipient:    strings.ToLower(strings.TrimSpace(q.Get("recipient"))),
		Since:        since,
	}
	if f.Outcome != "" && !slices.Contains(store.SpamOutcomes, f.Outcome) {
		writeProblem(w, r, http.StatusBadRequest, "invalid_param", "unknown outcome", string(f.Outcome))
		return
	}
	switch f.Verdict {
	case "", "ham", "suspect", "spam", "unclassified":
	default:
		writeProblem(w, r, http.StatusBadRequest, "invalid_param", "unknown verdict", f.Verdict)
		return
	}
	limit := spamLogDefaultLimit
	if raw := q.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			writeProblem(w, r, http.StatusBadRequest, "invalid_limit", "limit must be a positive integer", raw)
			return
		}
		limit = min(n, spamLogMaxLimit)
	}
	if raw := q.Get("cursor"); raw != "" {
		atRaw, idRaw, found := strings.Cut(raw, "-")
		at, err1 := strconv.ParseInt(atRaw, 10, 64)
		id, err2 := strconv.ParseInt(idRaw, 10, 64)
		if !found || err1 != nil || err2 != nil || at <= 0 {
			writeProblem(w, r, http.StatusBadRequest, "invalid_cursor", "cursor is not a value this endpoint returned", raw)
			return
		}
		f.BeforeAt, f.BeforeID = time.UnixMicro(at), id
	}
	// One extra record tells whether another page follows.
	f.Limit = limit + 1
	entries, err := s.store.Meta().ListSpamLog(r.Context(), f)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	page := spamLogPageDTO{Items: []spamLogItemDTO{}}
	if len(entries) > limit {
		entries = entries[:limit]
		last := entries[limit-1]
		next := strconv.FormatInt(last.At.UnixMicro(), 10) + "-" + strconv.FormatInt(last.ID, 10)
		page.Next = &next
	}
	for _, e := range entries {
		item := spamLogItemDTO{
			ID:               strconv.FormatInt(e.ID, 10),
			At:               e.At.UTC().Format(time.RFC3339Nano),
			Source:           e.Source,
			Verdict:          e.Verdict,
			Score:            e.Score,
			Outcome:          string(e.Outcome),
			Reason:           e.Reason,
			DeliveryOverride: e.DeliveryOverride,
			DeliveryCause:    string(e.DeliveryCause),
			Sender:           e.Sender,
			SenderDomain:     e.SenderDomain,
			Recipients:       e.Recipients,
			Subject:          e.Subject,
			MessageID:        e.MessageID,
		}
		if domains != nil {
			item.Subject = ""
		}
		if item.Recipients == nil {
			item.Recipients = []string{}
		}
		page.Items = append(page.Items, item)
	}

	// Reading subject lines is audited (REQ-ADM-332).
	if slices.ContainsFunc(page.Items, func(i spamLogItemDTO) bool { return i.Subject != "" }) {
		s.appendAudit(r.Context(), "admin.spam_log.read", "", store.OutcomeSuccess, "spam log query",
			map[string]string{
				"sender_domain": f.SenderDomain,
				"recipient":     f.Recipient,
				"outcome":       string(f.Outcome),
			})
	}
	writeJSON(w, http.StatusOK, page)
}
