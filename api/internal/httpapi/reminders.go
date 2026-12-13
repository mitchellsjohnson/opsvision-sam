package httpapi

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"strings"

	"opsvision/internal/closing"
	"opsvision/internal/domain"
	"opsvision/internal/notify"
	"opsvision/internal/period"
	"opsvision/internal/periodlock"
	"opsvision/internal/store"
)

// reminderMonths is how many closed months back a run looks for blank data
// points: the longest due rule (25 business days) plus the overdue stage
// ends within three months of a month's end.
const reminderMonths = 3

// RemindersResult is what one RunReminders did.
type RemindersResult struct {
	Emails, SlackPosts int
	// Skipped counts reminders already sent by an earlier run.
	Skipped int
	// Failed counts sends that failed; the next run tries them again.
	Failed int
}

// reminderItem is one blank data point an owner is reminded of.
type reminderItem struct{ metric, subject string }

// reminderGroup is the blank data points of one owner that fall in one stage
// of one due date.
type reminderGroup struct {
	owner string
	due   domain.Date
	stage closing.Stage
	items []reminderItem
}

// RunReminders sends the close reminders that are due today (UTC), for every
// tenant: an email to each owner of blank data points, and a post to the
// tenant's Slack webhook when it has one. Each occurrence (scorecard, month,
// stage, due date, channel and owner) is recorded before it is sent, so
// running it again the same day, or when a run is retried, sends nothing
// twice; a send that fails is forgotten so the next run retries it. A month
// that is locked sends no reminders. Failures of one tenant do not stop the
// others; the returned error says how many failed.
func (s *Server) RunReminders(ctx context.Context) (RemindersResult, error) {
	tenants, err := s.store.ListTenants(ctx)
	if err != nil {
		return RemindersResult{}, fmt.Errorf("list tenants: %w", err)
	}
	var total RemindersResult
	var failed []string
	for _, t := range tenants {
		if ctx.Err() != nil {
			return total, ctx.Err()
		}
		r, err := s.remindTenant(ctx, t)
		total.Emails += r.Emails
		total.SlackPosts += r.SlackPosts
		total.Skipped += r.Skipped
		total.Failed += r.Failed
		if err != nil {
			slog.Error("httpapi: reminders of a tenant failed", "tenant", t.ID, "err", err)
			failed = append(failed, t.ID)
		}
	}
	if len(failed) > 0 {
		return total, fmt.Errorf("reminders failed for %d tenant(s)", len(failed))
	}
	if total.Failed > 0 {
		return total, fmt.Errorf("%d reminder(s) could not be sent", total.Failed)
	}
	return total, nil
}

// reminderChannels are where one tenant's reminders go.
type reminderChannels struct {
	emails map[string]string // user ID to address
	slack  string            // webhook URL, "" when none
	names  map[string]string // user ID to display name
}

func (s *Server) remindTenant(ctx context.Context, t domain.Tenant) (RemindersResult, error) {
	var res RemindersResult
	scs, err := s.store.ListScorecards(ctx, t.ID)
	if err != nil {
		return res, err
	}
	if len(scs) == 0 {
		return res, nil
	}
	ms, err := s.store.ListMemberships(ctx, t.ID)
	if err != nil {
		return res, err
	}
	ch := reminderChannels{emails: map[string]string{}, names: map[string]string{}}
	for _, m := range ms {
		if m.Pending() {
			continue
		}
		if m.Email != "" {
			ch.emails[m.UserID] = m.Email
		}
		ch.names[m.UserID] = m.Name
	}
	if s.slack != nil && s.sealer != nil {
		w, err := s.store.GetSlackWebhook(ctx, t.ID)
		switch {
		case errors.Is(err, store.ErrNotFound):
		case err != nil:
			return res, err
		default:
			if url, err := s.openWebhook(ctx, t.ID, w); err != nil {
				slog.Warn("httpapi: a saved Slack webhook cannot be opened; reminders go by email only", "tenant", t.ID)
			} else {
				ch.slack = url
			}
		}
	}

	var errs []error
	for _, sc := range scs {
		r, err := s.remindScorecard(ctx, t, sc, ch)
		res.Emails += r.Emails
		res.SlackPosts += r.SlackPosts
		res.Skipped += r.Skipped
		res.Failed += r.Failed
		if err != nil {
			slog.Error("httpapi: reminders of a scorecard failed", "tenant", t.ID, "scorecard", sc.ID, "err", err)
			errs = append(errs, err)
		}
	}
	return res, errors.Join(errs...)
}

func (s *Server) remindScorecard(ctx context.Context, t domain.Tenant, sc domain.Scorecard, ch reminderChannels) (RemindersResult, error) {
	var res RemindersResult
	cfg, err := s.closeConfig(ctx, t.ID, sc.ID)
	if err != nil {
		return res, err
	}
	if cfg.Due.IsZero() && !slices.ContainsFunc(cfgDues(cfg), func(r domain.DueRule) bool { return !r.IsZero() }) {
		return res, nil // nothing has a due date, so nothing is ever due
	}
	locks, err := periodlock.Load(ctx, s.store, t.ID, sc.ID)
	if err != nil {
		return res, err
	}
	cal := s.calendar(t)
	today := closing.Today(s.now())
	months := make([]period.Period, 0, reminderMonths)
	for m := cal.Prev(cal.MonthOf(today.Time)); len(months) < reminderMonths; m = cal.Prev(m) {
		months = append(months, m)
	}
	var open []period.Period
	for _, m := range months {
		// A locked month's data is complete: it sends no collection reminders.
		if _, locked := locks.Covering(m); !locked {
			open = append(open, m)
		}
	}
	if len(open) == 0 {
		return res, nil
	}
	in, err := s.loadInput(ctx, t, sc.ID, fiscalYears(true, open...))
	if err != nil {
		return res, err
	}
	dir := closing.NewDirectory(nil, false)
	vl := newVersionLookup(in)
	var errs []error
	for _, month := range open {
		vi, ok := vl.at(month)
		if !ok {
			continue
		}
		stored := map[rowKey]domain.DataPoint{}
		for _, dp := range in.Data {
			stored[rowKey{dp.MeasureKey, dp.SubjectID, dp.Period}] = dp
		}
		overridden := map[overrideKey]bool{}
		for _, o := range in.Overrides {
			overridden[overrideKey{o.MetricKey, o.SubjectID, o.Period}] = true
		}
		type groupKey struct {
			owner string
			due   domain.Date
			stage closing.Stage
		}
		groups := map[groupKey]*reminderGroup{}
		var order []groupKey
		for _, pt := range expectedPoints(in, vi, month) {
			sub := pt.subject.id
			// The owner comes from the config; membership is checked when
			// the email address is looked up.
			owner := closing.OwnerOf(cfg, dir, pt.metric.Key, sub)
			if owner.Source == closing.FromNone {
				continue
			}
			due := closing.DueOf(cfg, cal, pt.metric.Key, pt.dataPeriod)
			if due.Source == closing.DueNone {
				continue
			}
			o := closing.OutcomeOf(pt.measures, func(k string) (domain.DataPoint, bool) {
				dp, ok := stored[rowKey{k, sub, pt.dataPeriod}]
				return dp, ok
			})
			st := closing.StateOf(o, overridden[overrideKey{pt.metric.Key, sub, pt.dataPeriod}], due, today)
			if st != closing.Missing && st != closing.Late {
				continue
			}
			stage, ok := closing.ReminderStage(due.Date, today)
			if !ok {
				continue
			}
			k := groupKey{owner.UserID, due.Date, stage}
			g := groups[k]
			if g == nil {
				g = &reminderGroup{owner: owner.UserID, due: due.Date, stage: stage}
				groups[k] = g
				order = append(order, k)
			}
			g.items = append(g.items, reminderItem{pt.metric.Name, pt.subject.name})
		}
		gs := make([]reminderGroup, 0, len(order))
		for _, k := range order {
			gs = append(gs, *groups[k])
		}
		slices.SortFunc(gs, func(a, b reminderGroup) int {
			if c := a.due.Compare(b.due.Time); c != 0 {
				return c
			}
			if c := strings.Compare(string(a.stage), string(b.stage)); c != 0 {
				return c
			}
			return strings.Compare(a.owner, b.owner)
		})
		if err := s.sendReminders(ctx, t, sc, cal, month, gs, ch, &res); err != nil {
			errs = append(errs, err)
		}
	}
	return res, errors.Join(errs...)
}

func cfgDues(c domain.CloseConfig) []domain.DueRule {
	out := make([]domain.DueRule, 0, len(c.Metrics))
	for _, m := range c.Metrics {
		out = append(out, m.Due)
	}
	return out
}

// reminderKey names one reminder occurrence. Every part is free of '#' (IDs
// are validated that way) or a fixed word.
func reminderKey(scorecardID string, month period.Period, due domain.Date, stage closing.Stage, channel, recipient string) string {
	return strings.Join([]string{scorecardID, month.String(), due.String(), string(stage), channel, recipient}, "#")
}

// sendReminders sends the groups of one month: one email per owner and
// group, and one Slack post per due date and stage listing every owner.
func (s *Server) sendReminders(ctx context.Context, t domain.Tenant, sc domain.Scorecard, cal period.Calendar, month period.Period, gs []reminderGroup, ch reminderChannels, res *RemindersResult) error {
	label := cal.Start(month).Format("January 2006")
	link := ""
	if s.appOrigin != "" {
		link = s.appOrigin + "/scorecards/" + url.PathEscape(sc.ID) + "/close?period=" + url.QueryEscape(month.String())
	}

	var errs []error
	// claim records the occurrence, then send; a failed send is released.
	claim := func(key string, send func() error, sent *int) {
		won, err := s.store.ClaimReminder(ctx, t.ID, key, s.now())
		if err != nil {
			res.Failed++
			errs = append(errs, err)
			return
		}
		if !won {
			res.Skipped++
			return
		}
		if err := send(); err != nil {
			res.Failed++
			if rerr := s.store.ReleaseReminder(ctx, t.ID, key); rerr != nil {
				errs = append(errs, rerr)
			}
			slog.Warn("httpapi: a reminder could not be sent", "tenant", t.ID, "scorecard", sc.ID, "err", err)
			errs = append(errs, err)
			return
		}
		*sent++
	}

	if s.email != nil {
		for _, g := range gs {
			addr, ok := ch.emails[g.owner]
			if !ok {
				continue // a former owner, or a member with no email
			}
			msg := reminderEmail(t, sc, label, g, ch.names[g.owner], link)
			msg.To = []string{addr}
			claim(reminderKey(sc.ID, month, g.due, g.stage, "email", g.owner),
				func() error { return s.email.Send(ctx, msg) }, &res.Emails)
		}
	}

	if ch.slack != "" {
		type slackKey struct {
			due   domain.Date
			stage closing.Stage
		}
		bySlack := map[slackKey][]reminderGroup{}
		var order []slackKey
		for _, g := range gs {
			k := slackKey{g.due, g.stage}
			if _, ok := bySlack[k]; !ok {
				order = append(order, k)
			}
			bySlack[k] = append(bySlack[k], g)
		}
		for _, k := range order {
			text := reminderSlack(t, sc, label, k.due, k.stage, bySlack[k], ch.names, link)
			claim(reminderKey(sc.ID, month, k.due, k.stage, "slack", "-"), func() error {
				return s.slack.Post(ctx, ch.slack, text)
			}, &res.SlackPosts)
		}
	}
	return errors.Join(errs...)
}

func stageHeadline(g closing.Stage, due domain.Date) string {
	switch g {
	case closing.StageUpcoming:
		return "due " + due.Format("Mon, Jan 2")
	case closing.StageDue:
		return "due today"
	}
	return "overdue since " + due.Format("Mon, Jan 2")
}

func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}

// reminderEmail composes one owner's email. Names come from the tenant's
// own configuration; the notify package strips line breaks from the subject.
func reminderEmail(t domain.Tenant, sc domain.Scorecard, label string, g reminderGroup, name, link string) notify.EmailMessage {
	var b strings.Builder
	if name != "" {
		fmt.Fprintf(&b, "Hello %s,\n\n", name)
	} else {
		b.WriteString("Hello,\n\n")
	}
	fmt.Fprintf(&b, "%s of your numbers for %s (%s) are %s and have not been received:\n\n",
		plural(len(g.items), "number", "numbers"), label, sc.Name, stageHeadline(g.stage, g.due))
	for _, it := range g.items {
		if it.subject != "" {
			fmt.Fprintf(&b, "  - %s (%s)\n", it.metric, it.subject)
		} else {
			fmt.Fprintf(&b, "  - %s\n", it.metric)
		}
	}
	if link != "" {
		fmt.Fprintf(&b, "\nSee the close board: %s\n", link)
	}
	fmt.Fprintf(&b, "\nYou get this reminder because you own these numbers in %s on OpsVision.\n", t.Name)
	return notify.EmailMessage{
		Subject: fmt.Sprintf("[%s] %s close: %s %s", t.Name, label, plural(len(g.items), "number", "numbers"), stageHeadline(g.stage, g.due)),
		Body:    b.String(),
	}
}

// reminderSlack composes the one post of a due date and stage. Every
// tenant-supplied part is escaped, so a name cannot mention the channel.
func reminderSlack(t domain.Tenant, sc domain.Scorecard, label string, due domain.Date, stage closing.Stage, gs []reminderGroup, names map[string]string, link string) string {
	total := 0
	for _, g := range gs {
		total += len(g.items)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "*%s* — %s close, %s: %s %s\n", notify.EscapeSlack(t.Name), label, notify.EscapeSlack(sc.Name),
		plural(total, "number", "numbers"), stageHeadline(stage, due))
	for _, g := range gs {
		owner := names[g.owner]
		if owner == "" {
			owner = closing.UnnamedMember
		}
		fmt.Fprintf(&b, "\n*%s*\n", notify.EscapeSlack(owner))
		for _, it := range g.items {
			if it.subject != "" {
				fmt.Fprintf(&b, "• %s (%s)\n", notify.EscapeSlack(it.metric), notify.EscapeSlack(it.subject))
			} else {
				fmt.Fprintf(&b, "• %s\n", notify.EscapeSlack(it.metric))
			}
		}
	}
	if link != "" {
		fmt.Fprintf(&b, "\n<%s|Open the close board>", link)
	}
	return b.String()
}
