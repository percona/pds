package service

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/percona/pds/adapter/internal/hub"
	"github.com/percona/pds/adapter/internal/store"
)

const (
	// burstThreshold is how many new alerts from one environment inside
	// burstWindow it takes to group them: the group opens with the next one.
	burstThreshold = 5
	burstWindow    = time.Minute
	// burstListed is how many alerts a group's message lists.
	burstListed = 20
)

// burstPass is what a pass changed in grouped messages. A group is edited once
// per pass however many of its alerts changed.
type burstPass struct {
	// dirty maps a group to the fingerprints of its alerts whose records
	// changed, which are saved once the message is edited.
	dirty map[string]map[string]bool
	// resolved holds the groups in which an alert resolved during the pass.
	resolved map[string]bool
}

func (b *burstPass) touch(group, fingerprint string) {
	if b.dirty == nil {
		b.dirty = map[string]map[string]bool{}
	}
	if b.dirty[group] == nil {
		b.dirty[group] = map[string]bool{}
	}
	b.dirty[group][fingerprint] = true
}

// startAlerts posts alerts that are new, grouping a burst from one environment.
// An alert that started inside the minute of an open group joins it.
func (p *teamPass) startAlerts(fresh []Alert) {
	byEnvironment := map[string][]Alert{}
	var environments []string
	for _, alert := range fresh {
		if _, seen := byEnvironment[alert.Environment]; !seen {
			environments = append(environments, alert.Environment)
		}
		byEnvironment[alert.Environment] = append(byEnvironment[alert.Environment], alert)
	}

	for _, environment := range environments {
		alerts := byEnvironment[environment]
		sort.SliceStable(alerts, func(i, j int) bool { return alerts[i].StartsAt.Before(alerts[j].StartsAt) })

		alerts = p.joinOpenGroups(environment, alerts)
		for len(alerts) > 0 {
			inMinute := 1
			for inMinute < len(alerts) && !alerts[inMinute].StartsAt.After(alerts[0].StartsAt.Add(burstWindow)) {
				inMinute++
			}
			if inMinute > burstThreshold {
				p.openGroup(environment, alerts[:inMinute])
				alerts = alerts[inMinute:]

				continue
			}
			row := p.alertRow(p.records[recordKey(store.NotificationAlert, alerts[0].ID)], alerts[0])
			p.post(row, p.alertCard(row))
			alerts = alerts[1:]
		}
	}
}

// joinOpenGroups adds each alert that started inside a group's first minute to
// that group, and returns the alerts left over.
func (p *teamPass) joinOpenGroups(environment string, alerts []Alert) []Alert {
	opened := map[string]time.Time{}
	for _, row := range p.records {
		if row.Kind != store.NotificationAlert || row.Environment != environment || row.BurstGroup == "" {
			continue
		}
		if start, ok := opened[row.BurstGroup]; !ok || row.StartedAt.Before(start) {
			opened[row.BurstGroup] = row.StartedAt
		}
	}
	if len(opened) == 0 {
		return alerts
	}

	groups := make([]string, 0, len(opened))
	for group := range opened {
		groups = append(groups, group)
	}
	slices.Sort(groups)

	var left []Alert
	for _, alert := range alerts {
		i := slices.IndexFunc(groups, func(group string) bool {
			start := opened[group]

			return !alert.StartsAt.Before(start) && !alert.StartsAt.After(start.Add(burstWindow))
		})
		if i < 0 {
			left = append(left, alert)

			continue
		}

		member := p.groupRows(groups[i])[0]
		row := p.alertRow(p.records[recordKey(store.NotificationAlert, alert.ID)], alert)
		row.OrganizationID, row.TeamID, row.ChannelRef, row.MessageRef, row.BurstGroup = member.OrganizationID, member.TeamID, member.ChannelRef, member.MessageRef, groups[i]
		p.records[recordKey(row.Kind, row.Fingerprint)] = row
		p.bursts.touch(groups[i], row.Fingerprint)
	}

	return left
}

// openGroup posts one message for a burst and keeps a record for each alert in it.
func (p *teamPass) openGroup(environment string, alerts []Alert) {
	rows := make([]store.ChatNotification, 0, len(alerts))
	for _, alert := range alerts {
		rows = append(rows, p.alertRow(p.records[recordKey(store.NotificationAlert, alert.ID)], alert))
	}

	ref, err := p.deps.Out.Post(p.ctx, p.token, p.mapping.ChannelRef, p.burstCard(environment, rows))
	if err != nil {
		p.failed("post", rows[0], err)

		return
	}

	group := p.mapping.ChannelRef + "/" + ref
	for _, row := range rows {
		row.OrganizationID, row.TeamID, row.ChannelRef, row.MessageRef, row.BurstGroup = p.mapping.OrganizationID, p.team.ID, p.mapping.ChannelRef, ref, group
		p.save(row)
	}
}

// groupRows are the records of the alerts held in one grouped message.
func (p *teamPass) groupRows(group string) []store.ChatNotification {
	var rows []store.ChatNotification
	for _, row := range p.records {
		if row.BurstGroup == group {
			rows = append(rows, row)
		}
	}
	sortBurst(rows)

	return rows
}

// sortBurst puts critical alerts before warnings, then the oldest first.
func sortBurst(rows []store.ChatNotification) {
	sort.Slice(rows, func(i, j int) bool {
		if (rows[i].Severity == hub.AlertCritical) != (rows[j].Severity == hub.AlertCritical) {
			return rows[i].Severity == hub.AlertCritical
		}
		if !rows[i].StartedAt.Equal(rows[j].StartedAt) {
			return rows[i].StartedAt.Before(rows[j].StartedAt)
		}

		return rows[i].Fingerprint < rows[j].Fingerprint
	})
}

// changeGroupMember keeps a state change of an alert held in a group, to be
// shown when the group's message is edited at the end of the pass.
func (p *teamPass) changeGroupMember(row store.ChatNotification) {
	p.records[recordKey(row.Kind, row.Fingerprint)] = row
	p.bursts.touch(row.BurstGroup, row.Fingerprint)
	if row.State == store.NotificationResolved {
		if p.bursts.resolved == nil {
			p.bursts.resolved = map[string]bool{}
		}
		p.bursts.resolved[row.BurstGroup] = true
	}
}

// flushGroups edits each changed group once, saves the records it changed, and
// replies in its thread when the last alert resolved.
func (p *teamPass) flushGroups() {
	groups := make([]string, 0, len(p.bursts.dirty))
	for group := range p.bursts.dirty {
		groups = append(groups, group)
	}
	slices.Sort(groups)

	for _, group := range groups {
		rows := p.groupRows(group)
		if len(rows) == 0 {
			continue
		}
		if !p.update(rows[0], p.burstCard(rows[0].Environment, rows)) {
			continue
		}

		for fingerprint := range p.bursts.dirty[group] {
			p.save(p.records[recordKey(store.NotificationAlert, fingerprint)])
		}
		if p.bursts.resolved[group] && countResolved(rows) == len(rows) {
			p.reply(rows[0], fmt.Sprintf("All resolved after %d min.", burstMinutes(rows)))
		}
	}
}

func countResolved(rows []store.ChatNotification) int {
	n := 0
	for _, row := range rows {
		if row.State == store.NotificationResolved {
			n++
		}
	}

	return n
}

// burstMinutes is how long the group took to clear, from its first alert to its
// last resolution, in whole minutes and at least one.
func burstMinutes(rows []store.ChatNotification) int {
	start, end := rows[0].StartedAt, time.Time{}
	for _, row := range rows {
		if row.StartedAt.Before(start) {
			start = row.StartedAt
		}
		if row.ResolvedAt != nil && row.ResolvedAt.After(end) {
			end = *row.ResolvedAt
		}
	}

	return max(1, int(end.Sub(start).Round(time.Minute)/time.Minute))
}

// burstCard is a group's message.
func (p *teamPass) burstCard(environment string, rows []store.ChatNotification) ChatCard {
	sortBurst(rows)
	resolved := countResolved(rows)
	heading := fmt.Sprintf("🔴 %d new alerts on %s in the last minute", len(rows), environment)
	switch {
	case resolved == len(rows):
		heading = fmt.Sprintf("✅ All %d resolved", len(rows))
	case resolved > 0:
		heading += fmt.Sprintf(": %d of %d resolved", resolved, len(rows))
	}

	listed := rows
	if len(listed) > burstListed {
		listed = listed[:burstListed]
	}
	lines := make([]string, 0, len(listed)+1)
	for _, row := range listed {
		lines = append(lines, burstLine(row))
	}
	if more := len(rows) - len(listed); more > 0 {
		lines = append(lines, fmt.Sprintf("and %d more", more))
	}

	return ChatCard{
		Heading: heading,
		Text:    strings.Join(lines, "\n"),
		Button:  &ChatButton{Label: "Open environment", URL: p.deps.PublicURL + environmentPath(environment)},
	}
}

func burstLine(row store.ChatNotification) string {
	on := ""
	if row.Database != "" {
		on = " on " + row.Database
	}

	switch {
	case row.State == store.NotificationResolved:
		return fmt.Sprintf("✅ Resolved after %d min: %s%s", resolvedMinutes(row), row.Title, on)
	case row.Severity == hub.AlertCritical:
		return "🔴 Critical: " + row.Title + on
	default:
		return "⚠️ Warning: " + row.Title + on
	}
}
