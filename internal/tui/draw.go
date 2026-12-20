package tui

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"

	"github.com/shukiv/gniza/internal/human"
)

// The screens drawn. Every screen is the same frame: a title bar, the
// tabs on a band, one panel, and a foot that says what is happening and,
// on a band of its own, what the keys do. What changes is the panel.

func (m Model) View() string {
	head := m.header()
	foot := m.footer()
	// The panel takes what the frame leaves, so the foot sits at the
	// bottom of the terminal rather than under the last line of content.
	// One line is left over, as Bubble Tea's alt screen wants.
	bodyHeight := m.height - lipgloss.Height(head) - lipgloss.Height(foot) - 1
	var body string
	switch m.mode {
	case modeForm:
		body = m.form.view(m.innerWidth())
	case modeConfirm:
		body = m.confirmView()
	case modeReveal:
		body = m.revealView()
	default:
		body = m.screenView()
		// A list taller than the panel shows the rows around the cursor
		// instead, so the tabs and the keys stay on the screen.
		if over := lipgloss.Height("\n"+body) - bodyHeight; m.height > 0 && over > 0 {
			m.overflow = over
			body = m.screenView()
		}
	}
	body = "\n" + body
	panel := sPanel.Width(max(m.width, 20))
	if bodyHeight > lipgloss.Height(body) {
		panel = panel.Height(bodyHeight)
	}
	return head + "\n" + panel.Render(body) + "\n" + foot
}

// innerWidth is what a panel's content may use.
func (m Model) innerWidth() int { return max(m.width-6, 20) }

func (m Model) header() string {
	page := m.pages[m.screen]
	left := sBrand.Render("Gniza")
	if host := m.hostname(); host != "" {
		left += "  " + sTitle.Render(host)
	}
	var right []string
	if page.Panel != "" {
		right = append(right, page.Panel)
	}
	if page.Version != "" {
		right = append(right, page.Version)
	}
	rightText := sMuted.Render(strings.Join(right, " · "))
	if page.Update != nil {
		rightText = sWarn.Render("update "+page.Update.Version+" available") + "  " + rightText
	}
	gap := m.width - lipgloss.Width(left) - lipgloss.Width(rightText) - 2
	if gap < 2 {
		gap = 2
	}
	title := " " + left + strings.Repeat(" ", gap) + rightText

	// The tabs on a band as wide as the terminal. Where they do not fit
	// with room around each, the ones not chosen lose theirs.
	tabRow := func(between string, off lipgloss.Style) string {
		out := sBand.Render(" ")
		for which := screen(0); which < screenCount; which++ {
			name := screenNames[which]
			if which == screenAccounts && m.choosing() {
				name = "Sources"
			}
			label := fmt.Sprintf("%d %s", which+1, name)
			if which > 0 {
				out += sBand.Render(between)
			}
			if which == m.screen {
				out += sTabOn.Render(label)
			} else {
				out += off.Render(label)
			}
		}
		return out
	}
	tabs := tabRow("  ", sTabOff)
	if lipgloss.Width(tabs) > m.width {
		tabs = tabRow(" ", sTabOff.UnsetPadding())
	}
	tabs += sBand.Render(strings.Repeat(" ", max(0, m.width-lipgloss.Width(tabs))))
	fit := lipgloss.NewStyle().MaxWidth(m.width)
	return fit.Render(title) + "\n" + fit.Render(tabs)
}

// hostname is the server's name, from whichever page has said it.
func (m Model) hostname() string {
	if m.loaded[screenOverview] {
		return decode[overview](m, screenOverview).Hostname
	}
	if m.loaded[screenDestinations] {
		return decode[destinationsPage](m, screenDestinations).Hostname
	}
	return ""
}

func (m Model) footer() string {
	width := max(m.width-2, 20)
	var lines []string
	for _, work := range m.pages[m.screen].Running {
		line := sWarn.Render("▶ ") + sTitle.Render(work.Doing+" "+work.Account)
		if work.Detail != "" {
			line += sMuted.Render(" · " + work.Detail)
		}
		if work.Known {
			line += "  " + bar(work.Percent, 20) + fmt.Sprintf(" %3.0f%%", work.Percent)
		} else if work.Waiting {
			line += sMuted.Render("  waiting")
		}
		lines = append(lines, " "+line)
	}
	if m.busy != "" {
		lines = append(lines, " "+sMuted.Render("… "+m.busy))
	}
	if m.err != "" {
		lines = append(lines, indent(banner("error", m.err, width-1)))
	}
	if m.flash != nil {
		lines = append(lines, indent(banner(m.flash.Kind, m.flash.Message, width-1)))
	}
	lines = append(lines, keyBand(m.width, m.keysHelp()...))
	return strings.Join(lines, "\n")
}

// keysHelp is the keys there are now, as key and label pairs.
func (m Model) keysHelp() []string {
	switch m.mode {
	case modeForm:
		return []string{"tab", "next field", "shift+tab", "back", "space", "toggle / cycle",
			"enter", "next, submit on the last", "ctrl+s", "submit", "esc", "cancel"}
	case modeConfirm:
		return []string{"y", "yes", "n", "no"}
	case modeReveal:
		return []string{"n", "I have written it down", "esc", "back"}
	}
	return append(m.screenKeys(), "1-7", "screens", "j/k", "move", "l", "logs", "r", "reread", "q", "quit")
}

// screenKeys names the keys this screen answers to.
func (m Model) screenKeys() []string {
	switch m.screen {
	case screenOverview:
		return []string{"b", "back up every account"}
	case screenDestinations:
		return []string{"a", "add", "t", "test", "K", "show recovery key", "n", "noted", "d", "remove"}
	case screenSchedules:
		return []string{"a", "add", "e", "edit", "R", "run now", "d", "remove"}
	case screenAccounts:
		if m.choosing() {
			return []string{"a", "folders", "m", "MySQL", "p", "PostgreSQL", "c", "containers", "d", "remove", "b", "back up", "B", "back up everything"}
		}
		return []string{"b", "back up", "B", "back up every account"}
	case screenLogs:
		return []string{"t", "next tab"}
	case screenSettings:
		return []string{"u", "check for an update", "i", "install it"}
	}
	return nil
}

func (m Model) confirmView() string {
	c := m.confirm
	width := min(m.innerWidth(), 72)
	body := sTitle.Render(clipWrap(c.question, width-2)) + "\n"
	if c.warning != "" {
		body += "\n" + banner("warn", c.warning, width-2) + "\n"
	}
	body += "\n" + chips("y", "yes, do it", "n", "no")
	box := sCard.Width(width).Render(body)
	return lipgloss.PlaceHorizontal(m.innerWidth(), lipgloss.Center, box)
}

func (m Model) revealView() string {
	card := m.reveal.card
	width := min(m.innerWidth(), 96)
	var b strings.Builder
	if m.reveal.justCreated {
		b.WriteString(sOK.Render("✓ ") + sTitle.Render("The destination is ready.") + "  This is its recovery key.\n\n")
	} else {
		b.WriteString(sTitle.Render("Recovery key") + "\n\n")
	}
	b.WriteString(banner("bad", "It exists nowhere but this server until you write it down somewhere else. "+
		"Without it, the backups on this destination cannot be read if this server is lost.", width-2) + "\n\n")
	rows := [][2]string{
		{"Server", card.Hostname},
		{"Destination", card.Destination},
		{"Repository", card.Repository},
		{"Restic URI", card.URI},
	}
	if card.ResticOptions != "" {
		rows = append(rows, [2]string{"Restic options", card.ResticOptions})
	}
	for _, r := range rows {
		b.WriteString(row(r[0], r[1]) + "\n")
	}
	b.WriteString(row("Password", sKey.Render(card.Password)) + "\n\n")
	b.WriteString(sMuted.Render("Keep it in a password manager, not in a file on this machine.") + "\n")
	b.WriteString(sMuted.Render("Press ") + sHint.Render("n") + sMuted.Render(" once it is written down; the warning on the destinations screen stops then."))
	return sAlert.Width(width).Render(b.String())
}

// grid draws rows under headers with the cursor's row lit, in the width
// there is. Columns take their natural width; when that is more than
// there is, the widest gives way first, so a long path or error shrinks
// before a name or a status does. Status words are coloured wherever
// they appear. hide is how many lines the page must lose to fit: the
// rows shown are then the ones around the cursor, with how many more
// there are above and below.
func grid(width int, cursor int, headers []string, rows [][]string, hide int) string {
	if len(rows) == 0 {
		return ""
	}
	from, to := window(len(rows), cursor, hide)
	const gap = 2
	widths := make([]int, len(headers))
	for i, h := range headers {
		widths[i] = lipgloss.Width(h)
	}
	for _, r := range rows {
		for i, cell := range r {
			if i < len(widths) {
				widths[i] = max(widths[i], lipgloss.Width(cell))
			}
		}
	}
	total := func() int {
		sum := gap * (len(widths) - 1)
		for _, w := range widths {
			sum += w
		}
		return sum
	}
	for total() > width {
		widest := 0
		for i, w := range widths {
			if w > widths[widest] {
				widest = i
			}
		}
		if widths[widest] <= 6 {
			break
		}
		widths[widest]--
	}
	line := func(cells []string, style func(i int, cell string) string, between string) string {
		parts := make([]string, len(widths))
		for i := range widths {
			cell := ""
			if i < len(cells) {
				cell = cells[i]
			}
			parts[i] = style(i, pad(cell, widths[i]))
		}
		return strings.Join(parts, between)
	}
	space := strings.Repeat(" ", gap)
	var b strings.Builder
	b.WriteString(" " + line(headers, func(_ int, cell string) string { return sHeader.Render(cell) }, space) + "\n")
	b.WriteString(sBorder.Render(strings.Repeat("─", min(total()+2, width))) + "\n")
	if from > 0 {
		b.WriteString(sMuted.Render(fmt.Sprintf(" ↑ %d more", from)) + "\n")
	}
	for i := from; i < to; i++ {
		r := rows[i]
		selected := i == cursor
		between := space
		if selected {
			between = sSelected.Render(space)
		}
		text := line(r, func(_ int, cell string) string {
			if t, is := tone(cell); is {
				if selected {
					return t.Inherit(sSelected).Render(cell)
				}
				return t.Render(cell)
			}
			if selected {
				return sSelected.Render(cell)
			}
			return cell
		}, between)
		if selected {
			text = sSelected.Render(" ") + text + sSelected.Render(" ")
		} else {
			text = " " + text + " "
		}
		b.WriteString(text + "\n")
	}
	if to < len(rows) {
		b.WriteString(sMuted.Render(fmt.Sprintf(" ↓ %d more", len(rows)-to)) + "\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

// window is the rows [from, to) of n that show when hide lines must go:
// as many as are left, never fewer than three, with the cursor in the
// middle where it can be. Two lines go to saying what is above and below.
func window(n, cursor, hide int) (from, to int) {
	if hide <= 0 {
		return 0, n
	}
	shown := max(n-hide-2, 3)
	if shown >= n {
		return 0, n
	}
	from = min(max(cursor-shown/2, 0), n-shown)
	return from, from + shown
}

// indent puts one space before every line.
func indent(text string) string {
	return " " + strings.ReplaceAll(text, "\n", "\n ")
}

func clipWrap(text string, width int) string {
	return lipgloss.NewStyle().Width(width).Render(text)
}

// --- overview ---

func (m Model) overviewView() string {
	v := decode[overview](m, screenOverview)
	width := m.innerWidth()
	var b strings.Builder

	// The verdict, in the server's words, with when the next backup is
	// on the right when there is room for it.
	mark, tone := "•", sMuted
	switch v.Severity {
	case "ok":
		mark, tone = "✓", sOK
	case "warn":
		mark, tone = "!", sWarn
	case "error", "bad":
		mark, tone = "✗", sBad
	}
	verdict := tone.Bold(true).Render(mark) + "  " + sTitle.Render(v.Sentence)
	if v.NextRunIn != "" {
		next := sMuted.Render("Next backup ") + sBrand.Render(v.NextRunIn)
		if room := width - lipgloss.Width(verdict) - lipgloss.Width(next); room >= 2 {
			verdict += strings.Repeat(" ", room) + next
		}
	}
	b.WriteString(clipWrap(verdict, width) + "\n\n")

	last := figure{label: "Last backup", value: "none yet", note: "nothing has run", tone: sMuted}
	if run := v.LastRun; run != nil {
		last.value = fmt.Sprintf("%d/%d succeeded", run.Succeeded, run.Accounts)
		last.tone = sOK
		if run.Failed > 0 || run.Partial > 0 {
			last.tone = sWarn
		}
		last.note = run.Policy
		if !run.StartedAt.IsZero() && !run.FinishedAt.IsZero() {
			last.note += " · " + since(run.FinishedAt.Sub(run.StartedAt))
		}
	}
	next := figure{label: "Next backup", value: "nothing scheduled", note: "no schedule is on", tone: sWarn}
	if v.NextRun != "" {
		next = figure{label: "Next backup", value: v.NextRun, note: v.NextRunPolicy + " · " + v.NextRunIn}
	}
	staging := figure{label: "Staging space", value: human.Bytes(v.StagingFree) + " free", note: "available for staging"}
	if v.SpaceTight {
		staging.tone, staging.note = sWarn, "tight: a large account may not fit"
	}
	b.WriteString(strip(width, last, next, staging) + "\n\n")

	b.WriteString(section("Destinations", width) + "\n")
	if len(v.Destinations) == 0 {
		b.WriteString(banner("warn", "No destination yet, so nothing is backed up. Press 2, then a, to add one.", width) + "\n")
	} else {
		rows := make([][]string, 0, len(v.Destinations))
		counted := false
		for _, d := range v.Destinations {
			// A census not taken yet is said, never drawn as a zero; an
			// old one says how old.
			c := d.Repository.Census
			backups, stored := "not counted yet", ""
			if c.MeasuredAt != nil {
				counted = true
				backups, stored = fmt.Sprint(c.Snapshots), human.Bytes(c.SizeBytes)
				if time.Since(*c.MeasuredAt) > 36*time.Hour { // nodestore.StaleAfter
					stored += ", " + ago(c.MeasuredAt)
				}
			}
			status := d.Status
			if d.LastCheckError != "" {
				status += ": " + d.LastCheckError
			}
			rows = append(rows, []string{d.Name, backups, stored, status})
		}
		b.WriteString(grid(width, -1, []string{"Name", "Backups", "Stored", "Status"}, rows, m.overflow) + "\n")
		if counted {
			b.WriteString(" " + sMuted.Render("Stored is the size after deduplication.") + "\n")
		}
	}

	b.WriteString("\n" + section("Last run", width) + "\n")
	if run := v.LastRun; run == nil {
		b.WriteString(" " + sMuted.Render("Nothing has run yet.") + "\n")
	} else {
		failed := sMuted
		if run.Failed > 0 {
			failed = sBad
		}
		parts := []string{
			sTitle.Render(run.Policy),
			sOK.Render(fmt.Sprintf("%d of %d succeeded", run.Succeeded, run.Accounts)),
			failed.Render(fmt.Sprintf("%d failed", run.Failed)),
		}
		if run.Partial > 0 {
			parts = append(parts, sWarn.Render(fmt.Sprintf("%d partial", run.Partial)))
		}
		parts = append(parts, human.Bytes(run.BytesAdded)+" added")
		if !run.StartedAt.IsZero() && !run.FinishedAt.IsZero() {
			parts = append(parts, since(run.FinishedAt.Sub(run.StartedAt)))
		}
		b.WriteString(clipWrap(" "+strings.Join(parts, sMuted.Render("   ")), width) + "\n")
	}
	if len(v.Attention) > 0 {
		b.WriteString("\n" + section("Needs attention", width) + "\n")
		for _, a := range v.Attention {
			mark := sWarn.Render("•")
			if a.Condition == "never" || a.Condition == "failed" {
				mark = sBad.Render("•")
			}
			b.WriteString(fmt.Sprintf("  %s %s  %s\n", mark, sTitle.Render(pad(a.User, 20)), sMuted.Render(a.Because)))
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// --- destinations ---

func (m Model) destinationsView() string {
	v := decode[destinationsPage](m, screenDestinations)
	width := m.innerWidth()
	if len(v.Destinations) == 0 {
		return empty(width, "No destination yet. Nothing is backed up until there is one.", "a", "add one")
	}
	rows := make([][]string, 0, len(v.Destinations))
	for _, d := range v.Destinations {
		key := "saved"
		if d.Repository.RecoveryNotedAt == nil {
			key = "NOT SAVED"
		}
		status := d.Status
		if d.LastCheckError != "" {
			status += ": " + d.LastCheckError
		}
		space := ""
		switch {
		case d.Space.Unsupported:
			space = "n/a"
		case d.Space.TotalBytes > 0:
			space = human.Bytes(d.Space.FreeBytes) + " free"
		}
		rows = append(rows, []string{d.Name, d.Type, key, space, d.Endpoint, status})
	}
	out := grid(width, m.cursor[screenDestinations],
		[]string{"Name", "Type", "Recovery key", "Space", "Where", "Status"}, rows, m.overflow)
	if len(v.Unnoted) > 0 {
		out += "\n\n" + banner("bad", fmt.Sprintf(
			"The recovery key for %s exists nowhere but this server. Press K to read it, then n once it is written down.",
			strings.Join(v.Unnoted, ", ")), width)
	}
	return out
}

// --- schedules ---

func (m Model) schedulesView() string {
	v := decode[schedulesPage](m, screenSchedules)
	width := m.innerWidth()
	// The save is refused for a destination whose recovery key is still
	// only here; said before the form rather than after it.
	recoveryFirst := ""
	if names := withoutRecoveryKey(v.Destinations); len(names) > 0 {
		recoveryFirst = sWarn.Render(clipWrap("The recovery key for "+strings.Join(names, ", ")+" is still only on this server, so a schedule that writes there is refused until it has been taken off: on Destinations press K to read it and n once it is stored elsewhere.", width)) + "\n\n"
	}
	if len(v.Policies) == 0 {
		return recoveryFirst + empty(width, "No schedule yet. A schedule is what makes backups happen on their own.", "a", "add one")
	}
	names := map[string]string{}
	for _, d := range v.Destinations {
		names[d.Repository.ID] = d.Name
	}
	rows := make([][]string, 0, len(v.Policies))
	for _, p := range v.Policies {
		state := "on"
		if !p.Enabled {
			state = "off"
		}
		var to []string
		for _, id := range p.RepositoryIDs {
			if name, known := names[id]; known {
				to = append(to, name)
			} else {
				to = append(to, id)
			}
		}
		covers := "every account"
		if len(p.Accounts) > 0 {
			covers = fmt.Sprintf("%d accounts", len(p.Accounts))
		}
		if p.IncludeSystem {
			covers += " + server"
		}
		next := ""
		if !p.Next.IsZero() {
			next = "in " + since(time.Until(p.Next))
		}
		keeps := fmt.Sprintf("%d/%d/%d", p.Retention.KeepDaily, p.Retention.KeepWeekly, p.Retention.KeepMonthly)
		rows = append(rows, []string{p.Name, state, p.ScheduleCron, next, covers, keeps, strings.Join(to, ", ")})
	}
	return recoveryFirst + grid(width, m.cursor[screenSchedules],
		[]string{"Name", "On", "When (cron)", "Next", "Covers", "Keep d/w/m", "Writes to"}, rows, m.overflow)
}

// --- accounts ---

// choosing says the accounts are what the operator chose, on a server
// without a panel, once the accounts page has said so.
func (m Model) choosing() bool {
	if !m.loaded[screenAccounts] {
		return false
	}
	return decode[accountsPage](m, screenAccounts).Choose != nil
}

func (m Model) accountsView() string {
	v := decode[accountsPage](m, screenAccounts)
	width := m.innerWidth()
	if len(v.Accounts) == 0 {
		if v.Choose != nil {
			hint := "Press a for folders, m for MySQL databases, p for PostgreSQL databases, c for containers and their stacks. Each thing ticked becomes a source that is backed up on its own."
			return empty(width, "Nothing is backed up yet.", "", "") + "\n\n" + sMuted.Render(clipWrap(hint, width))
		}
		return empty(width, "No accounts were found.", "", "") + "\n\n" +
			sMuted.Render(clipWrap("The panel lists no accounts on this server.", width))
	}
	rows := make([][]string, 0, len(v.Accounts))
	for _, a := range v.Accounts {
		state := a.Condition
		if a.Running {
			state = "running"
		}
		record := ""
		if a.Runs > 0 {
			record = fmt.Sprintf("%d/%d ok", a.Succeeded, a.Runs)
		}
		if v.Choose != nil {
			rows = append(rows, []string{a.User, whatWasChosen(a), state, ago(a.LastBackup), human.Bytes(a.SizeBytes), record, a.Because})
			continue
		}
		rows = append(rows, []string{a.User, state, ago(a.LastBackup), human.Bytes(a.SizeBytes),
			fmt.Sprint(len(a.Databases)), record, a.Because})
	}
	noun := "account"
	if v.Choose != nil {
		noun = "source"
	}
	summary := fmt.Sprintf("%s · %s protected", plural(len(v.Accounts), noun), fmt.Sprint(v.Protected))
	if v.Unprotected > 0 {
		summary += " · " + sBad.Render(fmt.Sprintf("%d never backed up", v.Unprotected))
	}
	header := []string{"Account", "State", "Last backup", "Size", "DBs", "Record", "Why"}
	if v.Choose != nil {
		header = []string{"Source", "What", "State", "Last backup", "Size", "Record", "Why"}
	}
	out := sMuted.Render(summary) + "\n\n" + grid(width, m.cursor[screenAccounts], header, rows, m.overflow)
	for _, warning := range v.Warnings {
		out += "\n" + banner("warn", warning, width)
	}
	return out
}

// whatWasChosen says in a few words what a source is.
func whatWasChosen(a account) string {
	if a.Source == nil {
		return a.HomeDir
	}
	var parts []string
	switch c := a.Source.Container; {
	case c != nil && c.Mount != "":
		// The mount says more than the volume's path on the host does.
		parts = append(parts, c.Engine+" "+c.Name+":"+c.Mount)
	case c != nil:
		parts = append(parts, c.Engine+" "+c.Name+" (description)")
	case a.Source.Path != "":
		parts = append(parts, a.Source.Path)
	}
	if n := len(a.Source.MySQL); n > 0 {
		parts = append(parts, plural(n, "MySQL db"))
	}
	if n := len(a.Source.PostgreSQL); n > 0 {
		parts = append(parts, plural(n, "PostgreSQL db"))
	}
	return strings.Join(parts, " · ")
}

// --- logs ---

func (m Model) logsView() string {
	v := decode[logsPage](m, screenLogs)
	width := m.innerWidth()
	var tabs []string
	for _, tab := range logTabs {
		label := tab
		if n, counted := v.Counts[tab]; counted && n > 0 {
			label = fmt.Sprintf("%s %d", tab, n)
		}
		if tab == m.logTab {
			tabs = append(tabs, sPill.Render(label))
		} else {
			tabs = append(tabs, sPillOff.Render(label))
		}
	}
	out := strings.Join(tabs, " ") + "\n\n"
	switch m.logTab {
	case "backups", "system":
		jobs := v.Jobs
		if m.logTab == "system" {
			jobs = v.System
		}
		if len(jobs) == 0 {
			return out + empty(width, "Nothing has run yet.", "", "")
		}
		rows := make([][]string, 0, len(jobs))
		for _, j := range jobs {
			var added uint64
			var secs float64
			problem := j.StagingErr
			var to []string
			for _, t := range j.Targets {
				added += t.BytesAdded
				secs += t.DurationSecs
				if t.Error != "" && problem == "" {
					problem = t.Error
				}
				if name, known := v.Destination[t.RepositoryID]; known {
					to = append(to, name)
				}
			}
			if problem == "" && len(j.Warnings) > 0 {
				problem = j.Warnings[0]
			}
			took := ""
			if secs > 0 {
				took = since(time.Duration(secs * float64(time.Second)))
			}
			started := j.StartedAt
			if started == nil {
				started = &j.QueuedAt
			}
			rows = append(rows, []string{when(started), j.Account, j.Status, human.Bytes(added), took, strings.Join(to, ", "), problem})
		}
		return out + grid(width, m.cursor[screenLogs],
			[]string{"Started", "Account", "Status", "Added", "Took", "To", "Problem"}, rows, m.overflow)
	case "restores":
		return out + restoreTable(width, m.cursor[screenLogs], v.Restores, m.overflow)
	case "lifecycle":
		if len(v.Lifecycle) == 0 {
			return out + empty(width, "No account has been created, changed or removed since Gniza was installed.", "", "")
		}
		rows := make([][]string, 0, len(v.Lifecycle))
		for _, e := range v.Lifecycle {
			ok := "ok"
			if !e.OK {
				ok = "failed"
			}
			rows = append(rows, []string{when(&e.At), e.Event, e.Account, ok, e.Detail})
		}
		return out + grid(width, m.cursor[screenLogs], []string{"At", "Event", "Account", "Result", "Detail"}, rows, m.overflow)
	case "service":
		if v.Service.Error != "" {
			return out + banner("warn", v.Service.Error, width)
		}
		lines := strings.Split(strings.TrimRight(v.Service.Text, "\n"), "\n")
		keep := max(m.height-12, 5)
		if len(lines) > keep {
			lines = lines[len(lines)-keep:]
		}
		for i, line := range lines {
			line = clip(line, width)
			switch {
			case strings.Contains(line, "level=ERROR"):
				line = sBad.Render(line)
			case strings.Contains(line, "level=WARN"):
				line = sWarn.Render(line)
			}
			lines[i] = line
		}
		return out + strings.Join(lines, "\n")
	}
	return out
}

func restoreTable(width, cursor int, restores []restoreRow, hide int) string {
	if len(restores) == 0 {
		return empty(width, "No restore has been asked for yet.", "", "")
	}
	rows := make([][]string, 0, len(restores))
	for _, r := range restores {
		what := r.Kind
		if r.ItemKind != "" {
			what = r.ItemKind
			if len(r.ItemNames) > 0 {
				what += ": " + strings.Join(r.ItemNames, ", ")
			}
		}
		where := r.RestoredTo
		if r.Error != "" {
			where = r.Error
		}
		rows = append(rows, []string{when(&r.QueuedAt), r.Account, what, r.Status, human.Bytes(r.BytesRestored), where})
	}
	return grid(width, cursor, []string{"Asked", "Account", "What", "Status", "Size", "Where / problem"}, rows, hide)
}

// --- restore ---

func (m Model) restoreView() string {
	v := decode[restorePage](m, screenRestore)
	width := m.innerWidth()
	out := restoreTable(width, m.cursor[screenRestore], v.Restores, m.overflow)
	return out + "\n\n" + sMuted.Render(clipWrap(
		"Asking for a restore from the terminal is not written yet. Until it is, the restore "+
			"forms are posted with curl as docs/guide/plain-server.md shows; what they do shows here.", width))
}

// --- settings ---

func (m Model) settingsView() string {
	v := decode[settingsPage](m, screenSettings)
	width := m.innerWidth()
	var b strings.Builder
	b.WriteString(sTitle.Render("This build") + "\n")
	b.WriteString(row("Version", v.Version) + "\n")
	switch {
	case v.Update.Installing:
		b.WriteString(row("Update", sWarn.Render("installing "+v.Update.Latest+"…")) + "\n")
	case v.Update.Error != "":
		b.WriteString(row("Update", sBad.Render(v.Update.Error)) + "\n")
	case v.Update.Newer:
		b.WriteString(row("Update", sWarn.Render(v.Update.Latest+" is published")+sMuted.Render("  press ")+sHint.Render("i")+sMuted.Render(" to install it")) + "\n")
	case v.Update.Latest != "":
		b.WriteString(row("Update", "none: "+v.Update.Latest+" is the newest") + "\n")
	}
	if v.LastChecked != "" {
		checked := v.LastChecked
		if v.CheckError != "" {
			checked += " · " + sWarn.Render(v.CheckError)
		}
		b.WriteString(row("Last checked", checked) + "\n")
	}
	b.WriteString("\n" + sTitle.Render("This server") + "\n")
	b.WriteString(row("Hostname", v.Settings.Hostname) + "\n")
	b.WriteString(row("Staging directory", fmt.Sprintf("%s  %s", v.Settings.StagingRoot, sMuted.Render(human.Bytes(v.StagingFree)+" free"))) + "\n")
	b.WriteString(row("Accounts at once", fmt.Sprint(v.Settings.MaxConcurrent)) + "\n")
	b.WriteString(row("restic", v.Settings.ResticBinary) + "\n")
	b.WriteString(row("restic cache", v.Settings.ResticCache) + "\n")
	b.WriteString(row("Configuration", v.Settings.ConfigDir) + "\n")
	if v.Settings.LogLevel != "" {
		b.WriteString(row("Log level", v.Settings.LogLevel) + "\n")
	}
	if v.Settings.UpdateChannel != "" {
		b.WriteString(row("Update channel", v.Settings.UpdateChannel) + "\n")
	}
	b.WriteString("\n" + sMuted.Render(clipWrap("Changing these from the terminal is not written yet; the settings form is posted with curl as the guide shows.", width)))
	return strings.TrimRight(b.String(), "\n")
}

// --- forms ---

func (f *form) view(width int) string {
	var b strings.Builder
	b.WriteString(sTitle.Render(f.title) + "\n\n")
	if f.err != "" {
		b.WriteString(banner("error", f.err, width) + "\n\n")
	}
	labelWidth := 20
	for i := range f.fields {
		if !f.shown(i) {
			continue
		}
		fld := &f.fields[i]
		focused := i == f.focus
		marker := "  "
		if focused {
			marker = sKey.Render("▸ ")
		}
		label := pad(fld.label, labelWidth)
		if focused {
			label = sTitle.Render(label)
		} else {
			label = sMuted.Render(label)
		}
		var control string
		switch fld.kind {
		case fieldChoice:
			parts := make([]string, len(fld.choices))
			for j, c := range fld.choices {
				if j == fld.chosen {
					parts[j] = sPill.Render(c.label)
				} else {
					parts[j] = sPillOff.Render(c.label)
				}
			}
			control = strings.Join(parts, " ")
		case fieldToggle:
			box := sMuted.Render("[ ]")
			if fld.on {
				box = sKey.Render("[x]")
			}
			control = box + " " + fld.label
			label = ""
			if focused {
				control = sTitle.Render("") + control
			}
		default:
			// One line each: a bar at the left of the field, lit when it
			// has the focus, and the text after it.
			edge := sBorder.Render("│ ")
			if focused {
				edge = sKey.Render("│ ")
			}
			control = edge + fld.input.View()
		}
		if fld.kind == fieldToggle {
			b.WriteString(marker + strings.Repeat(" ", labelWidth) + control + "\n")
		} else {
			b.WriteString(marker + label + control + "\n")
		}
		if fld.help != "" && focused {
			lead := "  " + strings.Repeat(" ", labelWidth)
			help := clipWrap(fld.help, max(width-labelWidth-4, 20))
			for _, l := range strings.Split(help, "\n") {
				b.WriteString(lead + sMuted.Render(l) + "\n")
			}
		}
	}
	return strings.TrimRight(b.String(), "\n")
}
