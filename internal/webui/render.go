package webui

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html/template"
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/shukiv/gniza/internal/agent"
	"github.com/shukiv/gniza/internal/answer"
	"github.com/shukiv/gniza/internal/human"
	"github.com/shukiv/gniza/internal/i18n"
	"github.com/shukiv/gniza/internal/nodestore"
	"github.com/shukiv/gniza/internal/notify"
	"github.com/shukiv/gniza/internal/update"
)

// page is the data every template receives.
type page struct {
	Title string
	Nav   string
	// Choosing says the accounts are the operator's choice rather than a
	// panel's list (panel.Chooser), so the rail calls the page by what it
	// is there: what to back up.
	Choosing bool
	CSRF     string
	Flash    *flash
	Data     any
	// RunningVersion is this binary's build, not the latest published release.
	RunningVersion string
	// Running is every backup and restore happening now. It is on the
	// page rather than in one place that lists runs, because somebody
	// who has just asked for one and sees nothing asks again.
	Running runningSet
	// Update is a published release newer than this build, when there is
	// one. It is on every operator page rather than on a page somebody
	// would have to think to visit: a backup program running a version
	// with a known fault should say so where it is being used.
	Update *updateNotice
	Assets assets
	// LiveURL is where the page fetches itself from to keep current, when
	// the browser's own address would not answer with it. See liveURLFor.
	LiveURL string
	// Fonts are the @font-face rules for this request. Where the
	// typefaces are fetched from depends on the panel, so they are
	// written per request rather than embedded in the stylesheet.
	Fonts template.CSS
	// Panel is what the control panel this runs on is called. Templates
	// that name it say {{$.Panel}}: the same page is served on cPanel and
	// on DirectAdmin, and it used to say cPanel on both.
	Panel string
	// FileDownloads says a link can hand the browser a file. Under
	// DirectAdmin the skin prints a plugin's answer inside its own page,
	// so a log or an archive would be read there as markup.
	FileDownloads bool
	// Document says the page arrived through the browser door, where no
	// panel wraps it, so the layout has to open and close a document of
	// its own around what is otherwise a fragment.
	Document bool
	// Cpanel says the panel is cPanel, for the pages that name one of
	// its mechanisms -- pkgacct, restorepkg, Restricted Restore, the WHM
	// plugin, the cPanel hooks. Those are not products with another
	// name on DirectAdmin: they do not exist there, so the copy that
	// names them is written twice rather than substituted.
	Cpanel bool
	// Lang is the language the page speaks, as HTML's lang attribute
	// takes it, and Dir the way it is written.
	Lang string
	Dir  string
}

// updateNotice is a release newer than the one running here.
type updateNotice struct {
	Version string
	Current string
	URL     string
}

// flash is a one-shot message shown at the top of a page.
type flash struct {
	Kind    string // ok, warn, error
	Message string
}

// render writes a page, or an error page if the template fails.
func (s *Server) render(w http.ResponseWriter, r *http.Request, name, title, nav string, data any) {
	s.renderWithCSRF(w, r, name, title, nav, data, s.csrfToken)
}

func (s *Server) renderWithCSRF(
	w http.ResponseWriter, r *http.Request, name, title, nav string, data any, csrf string,
) {
	s.renderStatus(w, r, http.StatusOK, name, title, nav, data, csrf)
}

// renderStatus draws a page under a status of the caller's choosing. The
// status is written after the headers and before the body: an error page
// whose status was written first went out without its content type.
func (s *Server) renderStatus(
	w http.ResponseWriter, r *http.Request, status int, name, title, nav string, data any, csrf string,
) {
	// These pages show repository passwords and private keys. A shared
	// browser, a back button, or a proxy that keeps a copy would each be
	// a way for the key to the backups to outlive the session that was
	// allowed to see it.
	w.Header().Set("Cache-Control", "no-store, max-age=0")
	w.Header().Set("Pragma", "no-cache")
	// The terminal reads the same view as data, in English: it has no
	// words of its own to put a translated title against.
	lang := s.languageFor(r)
	if wantsData(r) {
		lang = i18n.Default
	}
	view := page{
		// A title is a key to its words, or a name -- an account's -- that
		// is not one and so comes back as itself.
		Title: i18n.T(lang, title), Nav: nav, CSRF: csrf,
		Lang: i18n.HTMLLang(lang), Dir: i18n.Dir(lang),
		Flash: flashFrom(r), Data: data, Assets: s.assets,
		Fonts:          fontFaces(fontBaseFor(r)),
		LiveURL:        liveURLFor(r),
		RunningVersion: agent.Version,
		Panel:          s.panelName(),
		FileDownloads:  s.accountDownloads(),
		Document:       documentOf(r),
		Cpanel:         s.panelName() == "cPanel",
		Choosing:       s.choosing(),
	}
	// An account-facing request is confined to the account that opened
	// the socket, here as everywhere: another customer's restore is not
	// theirs to see. An operator's request carries no account and sees
	// the server's work.
	//
	// A store that cannot be read is not a reason to fail the page: the
	// strip is a convenience, and every page still says what it says.
	if s.engine != nil {
		if running, err := runningWorkFor(s.engine.Store(), accountOf(r)); err != nil {
			s.log.Error("read what is running", "error", err)
		} else {
			view.Running = running
		}
		// Operators only. A customer cannot upgrade this server and has
		// no use for knowing which version it runs.
		if accountOf(r) == "" {
			view.Update = s.updateNotice()
		}
	}

	// Operators only. The account-facing pages print a subset of their
	// view on purpose, and the rest is not a customer's to read.
	if wantsData(r) && accountOf(r) == "" {
		s.answer(w, status, view)
		return
	}

	// Rendered to a buffer first: a template that fails halfway through
	// would otherwise leave a half-written page with a 200 on it.
	set, err := s.pageIn(name, lang)
	if err != nil {
		s.log.Error("no template", "template", name, "language", lang, "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	var buffer bytes.Buffer
	if err := set.ExecuteTemplate(&buffer, "layout", view); err != nil {
		s.log.Error("render template", "template", name, "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// The interface is served through WHM; nothing here should be framed
	// by anything else or sniffed into another type.
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "same-origin")
	w.WriteHeader(status)
	_, _ = buffer.WriteTo(w)
}

// wantsData says the request asked for the page as data rather than as
// HTML. The terminal interface asks; a browser never does.
func wantsData(r *http.Request) bool {
	return strings.Contains(r.Header.Get("Accept"), answer.Header)
}

// answer writes the page as data: the same view the template would have
// drawn, without the stylesheet, the fonts or the navigation.
func (s *Server) answer(w http.ResponseWriter, status int, view page) {
	data, err := json.Marshal(view.Data)
	if err != nil {
		s.log.Error("answer a page as data", "page", view.Nav, "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	out := answer.Page{
		Title: view.Title, Nav: view.Nav, CSRF: view.CSRF, Data: data,
		Version: view.RunningVersion, Panel: view.Panel,
	}
	if view.Flash != nil {
		out.Flash = &answer.Flash{Kind: view.Flash.Kind, Message: view.Flash.Message}
	}
	for _, work := range view.Running {
		out.Running = append(out.Running, answer.Running{
			Account: work.Account, Doing: work.Doing, Waiting: work.Waiting,
			Detail: work.Detail, Percent: work.Percent, Known: work.Known,
		})
	}
	if view.Update != nil {
		out.Update = &answer.Update{Version: view.Update.Version, Current: view.Update.Current, URL: view.Update.URL}
	}
	body, err := json.Marshal(out)
	if err != nil {
		s.log.Error("answer a page as data", "page", view.Nav, "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", answer.Header+"; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

// updateNotice reports a release newer than this build, or nil.
//
// Nothing here asks GitHub: the answer is whatever the daily check stored,
// so drawing a page never waits on somebody else's service.
func (s *Server) updateNotice() *updateNotice {
	// Turning the check off turns the banner off with it. Otherwise the
	// last answer it ever got would sit at the top of every page for
	// ever, and the tick would look broken.
	if settings, err := s.engine.Store().Settings(); err == nil && settings.NoUpdateCheck {
		return nil
	}
	state, err := s.engine.Store().UpdateState()
	if err != nil {
		s.log.Error("read the last update check", "error", err)
		return nil
	}
	if !update.Newer(agent.Version, state.Version) {
		return nil
	}
	return &updateNotice{Version: state.Version, Current: agent.Version, URL: state.URL}
}

// redirect sends the operator back to a page with a message.
//
// The target is a bare query string, so the browser resolves it against the
// current script. WHM serves the plugin behind a per-session token in the
// path, and cpsrvd will not route anything after the .cgi name — so every
// route travels in "p" rather than in the path. See docs/adr/0008.
func (s *Server) redirect(w http.ResponseWriter, r *http.Request, path, kind, message string) {
	route := strings.TrimPrefix(path, "/")

	// A caller may pass "restore?account=x"; keep those parameters.
	query := url.Values{}
	if base, extra, found := strings.Cut(route, "?"); found {
		route = base
		if parsed, err := url.ParseQuery(extra); err == nil {
			query = parsed
		}
	}
	query.Set("p", route)
	query.Set("kind", kind)
	query.Set("msg", message)

	// Written directly rather than through http.Redirect, which resolves a
	// query-only reference against the request path and emits an absolute
	// one. WHM serves the plugin behind a /cpsessNNN token in the path, so
	// an absolute path drops the token and the browser lands on a 401.
	location := "?" + query.Encode()
	w.Header().Set("Location", location)

	// Still a 303, so the terminal and a browser go on as before; a script
	// that asked for data gets the outcome in the body as well, and does
	// not have to take the Location apart to learn whether it worked.
	if wantsData(r) && accountOf(r) == "" {
		body, err := json.Marshal(answer.Outcome{
			Kind: kind, Message: message, Location: location, Restore: query.Get("restore"),
		})
		if err == nil {
			w.Header().Set("Content-Type", answer.Header+"; charset=utf-8")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.WriteHeader(http.StatusSeeOther)
			_, _ = w.Write(body)
			return
		}
		s.log.Error("answer a form's outcome as data", "error", err)
	}
	w.WriteHeader(http.StatusSeeOther)
}

// queuedRestore is a page to go back to after queuing a restore, carrying
// the restore's id: the page shows that restore, and a script follows it.
func queuedRestore(back, id string) string {
	separator := "?"
	if strings.Contains(back, "?") {
		separator = "&"
	}
	return back + separator + "restore=" + url.QueryEscape(id)
}

func (s *Server) fail(w http.ResponseWriter, r *http.Request, status int, err error) {
	s.log.Error("request failed", "path", r.URL.Path, "error", err)
	s.renderStatus(w, r, status, "error.html", "Problem", "", err.Error(), s.csrfToken)
}

// failUser keeps an account-side failure on the account side of the trust
// boundary. Backend errors can contain repository addresses and root-owned
// paths, and the WHM error layout is allowed to carry privileged controls.
func (s *Server) failUser(w http.ResponseWriter, r *http.Request, status int, err error) {
	s.log.Error("account request failed", "account", accountOf(r),
		"path", r.URL.Path, "error", err)
	http.Error(w, i18n.T(s.languageFor(r), "user.refused.failed"), status)
}

func flashFrom(r *http.Request) *flash {
	message := r.URL.Query().Get("msg")
	if message == "" {
		return nil
	}
	kind := r.URL.Query().Get("kind")
	if kind != "ok" && kind != "warn" && kind != "error" {
		kind = "ok"
	}
	return &flash{Kind: kind, Message: message}
}

// renderUser draws an account-facing page. It uses the same machinery as
// the operator's pages and its own layout: a customer is not an operator,
// and none of the operator's navigation means anything to them.
func (s *Server) renderUser(w http.ResponseWriter, r *http.Request, name string, data any) {
	w.Header().Set("Cache-Control", "no-store, max-age=0")
	w.Header().Set("Pragma", "no-cache")
	nav := "overview"
	switch name {
	case "user_browse.html":
		nav = "restore"
	case "user_logs.html":
		nav = "logs"
	}
	s.renderWithCSRF(w, r, name, i18n.T(s.languageFor(r), "user.title"), nav, data, s.userCSRFToken(accountOf(r)))
}

// templateFuncs are the functions every page is parsed with. The ones that
// put words on the page speak English here; pageIn gives each language a
// copy of its own (spoken).
func templateFuncs() template.FuncMap {
	funcs := template.FuncMap{
		// strong and mono are a value put into a sentence, in bold or in
		// the code face: the program builds the markup, and a translation
		// only says where it goes (i18n.HTML).
		"strong": func(value any) template.HTML {
			return template.HTML(`<b class="cpr:text-base-content">` + template.HTMLEscapeString(fmt.Sprint(value)) + `</b>`) //nolint:gosec // escaped
		},
		"mono": func(value any) template.HTML {
			return template.HTML(`<span class="cpr:mono">` + template.HTMLEscapeString(fmt.Sprint(value)) + `</span>`) //nolint:gosec // escaped
		},
		// tag is the same for a value whose look the template chooses: the
		// element and its classes are the template's, the value escaped.
		"tag": func(name, class string, value any) (template.HTML, error) {
			switch name {
			case "b", "em", "strong", "span", "code":
			default:
				return "", fmt.Errorf("tag: %q is not an element a sentence holds", name)
			}
			open := "<" + name
			if class != "" {
				open += ` class="` + template.HTMLEscapeString(class) + `"`
			}
			return template.HTML(open + ">" + template.HTMLEscapeString(fmt.Sprint(value)) + "</" + name + ">"), nil //nolint:gosec // escaped
		},
		// link is a link put into a sentence, which the words name and the
		// template places. One that leaves the interface opens in a tab of
		// its own.
		"link": func(href, class string, words any) (template.HTML, error) {
			external := strings.HasPrefix(href, "https://") || strings.HasPrefix(href, "http://")
			if !external && !strings.HasPrefix(href, "?") && !strings.HasPrefix(href, "#") {
				return "", fmt.Errorf("link: %q is not an address this interface links to", href)
			}
			out := `<a class="` + template.HTMLEscapeString(class) + `" href="` + template.HTMLEscapeString(href) + `"`
			if external {
				out += ` target="_blank" rel="noopener noreferrer"`
			}
			return template.HTML(out + ">" + template.HTMLEscapeString(fmt.Sprint(words)) + "</a>"), nil //nolint:gosec // escaped
		},
		"bytes": humanBytes,
		// kindTitle and eventTitle name a stored channel's kind and
		// events the way the operator chose them, rather than showing
		// the identifiers they are stored as.
		"kindTitle": func(kind string) string { return notify.Kind(kind).Title() },
		"add":       func(a, b int) int { return a + b },
		// hostKeyFile turns an ssh key type into the name of the public
		// key file on the far side, so the page can say exactly what to
		// run there to check the fingerprint.
		"hostKeyFile": func(keyType string) string {
			name := strings.TrimPrefix(keyType, "ssh-")
			if base, _, found := strings.Cut(name, "-"); found {
				name = base
			}
			return name
		},
		// keepsSet and keepsSaid describe a retention policy in the words
		// an operator wrote it in, rather than as five numbers most of
		// which are zero.
		"keepsSet": func(keeps nodestore.Retention) bool {
			return keeps.KeepLast+keeps.KeepDaily+keeps.KeepWeekly+
				keeps.KeepMonthly+keeps.KeepYearly > 0
		},
		"keepsSaid": func(keeps nodestore.Retention) string {
			var parts []string
			for _, said := range []struct {
				count int
				unit  string
			}{
				{keeps.KeepLast, "most recent"}, {keeps.KeepDaily, "daily"},
				{keeps.KeepWeekly, "weekly"}, {keeps.KeepMonthly, "monthly"},
				{keeps.KeepYearly, "yearly"},
			} {
				if said.count > 0 {
					parts = append(parts, fmt.Sprintf("%d %s", said.count, said.unit))
				}
			}
			if len(parts) == 0 {
				return "nothing"
			}
			return strings.Join(parts, ", ")
		},
		"eventTitle": func(event string) string { return notify.Event(event).Title() },
		// channelWhere is the one detail that tells two channels of the
		// same kind apart, without ever showing a credential.
		"channelWhere": func(channel nodestore.Channel) string {
			switch notify.Kind(channel.Kind) {
			case notify.KindSMTP:
				return channel.Config["to"]
			case notify.KindNtfy:
				return channel.Config["topic"]
			case notify.KindTelegram:
				return channel.Config["chat_id"]
			case notify.KindWebhook:
				if parsed, err := url.Parse(channel.Config["url"]); err == nil && parsed.Host != "" {
					return parsed.Host
				}
			}
			return ""
		},
		// pkgacctMeaning explains a probed flag in terms of what it does
		// to a backup. The names are cPanel's and read as though Gniza
		// were leaving something out; it is the opposite.
		"pkgacctMeaning": func(name string) string {
			switch name {
			case "nocompress":
				return "pkgacct can write its archive uncompressed, which is what lets " +
					"restic store only what changed between one night and the next."
			case "skipdb":
				return "pkgacct can leave databases out of its archive, so Gniza can dump " +
					"each one separately instead. They are backed up either way."
			case "skiphomedir":
				return "pkgacct can leave the home directory out of its archive, so Gniza " +
					"can back it up as files. It is backed up either way."
			case "skipmail":
				return "pkgacct can leave the account's mail messages out of its archive, " +
					"which a schedule that skips email needs."
			case "skipmailconfig":
				return "pkgacct can leave the mail configuration out of its archive. This is " +
					"the one that matters: the mailbox names and their password hashes are " +
					"in the configuration, not in the mail itself."
			}
			return ""
		},
		// took renders how long a run lasted, in the unit someone would
		// say it in.
		"took": humanTook,
		// ranFor is how long a run took from its start to its finish, and
		// tookSecs the same for a number of seconds.
		"ranFor": func(run nodestore.Job) string {
			if run.StartedAt == nil || run.FinishedAt == nil {
				return ""
			}
			return humanTook(run.FinishedAt.Sub(*run.StartedAt))
		},
		"tookSecs": func(seconds float64) string {
			return humanTook(time.Duration(seconds * float64(time.Second)))
		},
		"staged":      stagedWords,
		"stagedPart":  stagedPart,
		"skippedPart": skippedPart,
		"count":       countedNumber,
		"percent": func(value float64) string {
			// Half rounds up: 42.5% reads as 43%, not 42%, which is what
			// anyone watching a bar expects of the number beside it.
			return fmt.Sprintf("%.0f%%", math.Round(value))
		},
		// Sort keys for the tables. What a cell shows and what it sorts
		// by are different things: "2 h ago" and "6.2 MiB new of 152.5
		// MiB" sort as nonsense, so the cell carries a number as well.
		"unix": func(t time.Time) int64 {
			if t.IsZero() {
				return 0
			}
			return t.Unix()
		},
		"unixPtr": func(t *time.Time) int64 {
			if t == nil {
				return 0
			}
			return t.Unix()
		},
		"addedBytes": func(targets []nodestore.JobTarget) uint64 {
			var total uint64
			for _, target := range targets {
				total += target.BytesAdded
			}
			return total
		},
		"stampPtr": func(t *time.Time) string {
			if t == nil {
				return "—"
			}
			return t.Local().Format("2006-01-02 15:04")
		},
		"short": func(s string) string {
			if len(s) > 12 {
				return s[:12]
			}
			return s
		},
		"join":  strings.Join,
		"lower": strings.ToLower,
		"title": strings.Title, //nolint:staticcheck // ASCII labels only
	}
	for name, fn := range spoken(i18n.Default) {
		funcs[name] = fn
	}
	return funcs
}

// spoken are the functions that put words on a page, in lang: t for words,
// th for words with a value built as HTML in them, and the dates and times
// that read as words.
func spoken(lang string) template.FuncMap {
	return template.FuncMap{
		"t":   func(key string, args ...any) string { return i18n.T(lang, key, args...) },
		"th":  func(key string, args ...any) template.HTML { return i18n.HTML(lang, key, args...) },
		"ago": func(t *time.Time) string { return humanAgoIn(lang, t) },
		"agoTime": func(t time.Time) string {
			return humanAgoIn(lang, &t)
		},
		"stamp": func(t time.Time) string {
			if t.IsZero() {
				return i18n.T(lang, "common.time.never")
			}
			return t.Local().Format("2006-01-02 15:04")
		},
	}
}

// pageIn is the page's template set speaking lang. The sets parsed at start
// are never executed -- html/template will not copy a set once it has run
// -- so every language, English too, draws from a copy of its own, made the
// first time it is asked for.
func (s *Server) pageIn(name, lang string) (*template.Template, error) {
	s.spokenMu.Lock()
	defer s.spokenMu.Unlock()
	key := lang + "/" + name
	if set, ok := s.spoken[key]; ok {
		return set, nil
	}
	base, known := s.templates[name]
	if !known {
		return nil, fmt.Errorf("no page %s", name)
	}
	set, err := base.Clone()
	if err != nil {
		return nil, err
	}
	set.Funcs(spoken(lang))
	if s.spoken == nil {
		s.spoken = map[string]*template.Template{}
	}
	s.spoken[key] = set
	return set, nil
}

func humanBytes(value uint64) string { return human.Bytes(value) }

// humanTook renders how long a run lasted, in the unit somebody would say
// it in.
func humanTook(d time.Duration) string {
	switch {
	case d <= 0:
		return ""
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm %02ds", int(d.Minutes()), int(d.Seconds())%60)
	default:
		return fmt.Sprintf("%dh %02dm", int(d.Hours()), int(d.Minutes())%60)
	}
}

func humanAgo(t *time.Time) string { return humanAgoIn(i18n.Default, t) }

// humanAgoIn is how long ago t was, in lang.
func humanAgoIn(lang string, t *time.Time) string {
	if t == nil || t.IsZero() {
		return i18n.T(lang, "common.time.never")
	}
	elapsed := time.Since(*t)
	switch {
	case elapsed < time.Minute:
		return i18n.T(lang, "common.time.just_now")
	case elapsed < time.Hour:
		return i18n.T(lang, "common.time.minutes_ago", "count", int(elapsed.Minutes()))
	case elapsed < 48*time.Hour:
		return i18n.T(lang, "common.time.hours_ago", "count", int(elapsed.Hours()))
	default:
		return i18n.T(lang, "common.time.days_ago", "count", int(elapsed.Hours()/24))
	}
}
