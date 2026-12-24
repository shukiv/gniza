// Package bugreport turns what an operator saw into something a maintainer
// can act on.
//
// A bug report that says "the restore failed" costs a round trip to find
// out which restore, on what, running what version. So the report carries
// the answers: versions, the failures this server has recorded, the
// settings that shape behaviour, and the last lines the service logged.
//
// Nothing here leaves the server on its own. The report is built, shown
// and handed over as a file; the operator files it as an issue on the
// tracker at PublicReportURL, a page a person fills in. So the contents are
// chosen rather than swept up -- no credentials, repository passwords or
// tokens -- and log lines pass through a redactor first. That the operator
// carries the report themselves is what makes the redaction matter: they
// are the last check, and they see the whole thing before it goes.
package bugreport

import (
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// PublicReportURL is where a bug report is filed: this project's issues,
// which anybody can open in a browser and which need nothing installed.
//
// It is a page a person fills in, not an API this program posts to. An
// endpoint that accepts reports with nobody behind them needs a
// credential, and there is no credential a plugin published to every
// cPanel server could hold without publishing it too. NewIssueURL fills
// that page in from what the operator typed.
const PublicReportURL = "https://github.com/shukiv/gniza/issues"

// Safe returns a separate copy suitable for both preview and download.
// User text is redacted too: the operator wrote it, but they may have
// pasted a log line into it.
func (r Report) Safe() Report {
	out := Report{Subject: Redact(r.Subject), Body: Redact(r.Body)}
	for _, section := range r.Sections {
		out.Sections = append(out.Sections, Section{
			Title: Redact(section.Title), Text: Clip(Redact(section.Text), MaxSectionBytes),
		})
	}
	return out
}

// Validate holds the report to what the public form accepts, so a report
// is refused here rather than after somebody has carried it there.
func (r Report) Validate() error {
	if strings.TrimSpace(r.Subject) == "" || strings.TrimSpace(r.Body) == "" {
		return fmt.Errorf("a report needs a subject and a description of what happened")
	}
	if !utf8.ValidString(r.Subject) || len(r.Subject) > 255 || strings.ContainsAny(r.Subject, "\r\n") {
		return fmt.Errorf("the subject must be one line of valid text, at most 255 bytes")
	}
	if !utf8.ValidString(r.Body) || len(r.Body) > 20000 {
		return fmt.Errorf("the description must be valid text, at most 20,000 bytes; shorten it before previewing")
	}
	if len(r.Sections) > 20 {
		return fmt.Errorf("the report has too many diagnostic sections (maximum 20)")
	}
	return nil
}

// Report is one bug report, before it becomes an issue.
type Report struct {
	Subject string
	Body    string
	// Sections are the gathered facts, in the order they are shown.
	Sections []Section
}

// Section is one heading and what is under it.
type Section struct {
	Title string
	Text  string
}

// MaxSectionBytes caps each section. A journal that has been shouting for
// a week must not turn one report into a megabyte nobody reads.
const MaxSectionBytes = 16 << 10

// Markdown renders the whole report: what the operator wrote, then each
// section under its heading.
func (r Report) Markdown() string {
	var out strings.Builder
	out.WriteString(strings.TrimSpace(r.Body))
	out.WriteString("\n")
	for _, section := range r.Sections {
		text := strings.TrimSpace(section.Text)
		if text == "" {
			continue
		}
		fmt.Fprintf(&out, "\n### %s\n\n```\n%s\n```\n", section.Title, text)
	}
	out.WriteString("\n---\n")
	fmt.Fprintf(&out, "Reported from Gniza on %s.\n",
		time.Now().UTC().Format("2006-01-02 15:04 UTC"))
	return out.String()
}

// secrets are the shapes a credential takes in a log line. Each keeps its
// name and loses its value: "password=hunter2" says more than "[redacted]"
// alone, and the name is what makes the line still readable.
//
// What is kept is what the pattern captured as ${name}. It used to be
// guessed by cutting the match at its first "=" or ":", which kept a
// base64 secret whole ("Bearer abc=" became "Bearer abc=[removed]").
var secrets = []struct {
	pattern *regexp.Regexp
	keep    string
}{
	// A private key block, first: the key=value shape below would take
	// "-----BEGIN" in "private_key: -----BEGIN ..." for the whole value
	// and leave the key itself behind.
	{regexp.MustCompile(`(?s)-----BEGIN [A-Z ]*PRIVATE KEY-----.*?-----END [A-Z ]*PRIVATE KEY-----`), "[removed]"},
	// A bearer token or basic credentials, before the key=value shape
	// takes "Bearer" for the value and leaves the token after it.
	{regexp.MustCompile(`(?i)\b(?P<name>(?:Bearer|Basic)\s+)\S+`), "${name}[removed]"},
	{regexp.MustCompile(`(?i)\b(?P<name>(?:AWS_SECRET_ACCESS_KEY|RESTIC_PASSWORD|B2_ACCOUNT_KEY)\S*?\s*[:=]?\s*)\S+`), "${name}[removed]"},
	// A URL carrying a user and password.
	{regexp.MustCompile(`(?i)\b(?P<name>[a-z0-9+.-]+://[^/\s:@]+:)[^/\s@]+@`), "${name}[removed]@"},
	// Telegram's bot token is part of the URL path.
	{regexp.MustCompile(`(?P<name>/bot)\d+:[A-Za-z0-9_-]+`), "${name}[removed]"},
	// GitHub's own token shapes, in case one is pasted into a log line.
	{regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{16,}`), "[removed]"},
}

// Redact removes what must not travel, keeping enough shape that the line
// still reads.
//
// It is a net rather than a proof: the sections this program builds carry
// no credentials by construction, and this is the second line of defence
// for the one section that is not built but copied -- the service log.
func Redact(text string) string {
	for _, secret := range secrets {
		text = secret.pattern.ReplaceAllString(text, secret.keep)
	}
	return redactKeyed(text)
}

// keyed is a key naming a secret and what separates it from its value. A
// long word counts anywhere in a name (PGPASSWORD, accessToken,
// clientSecret); a short one only alone or joined by _ or - (repo_pass,
// x-api-key), since "passed:", "domainkey=" and "author=" are words of
// their own. The key's quotes may come escaped: slog quotes a value that
// holds JSON, and \"password\":\"x\" is what the journal then has.
var keyed = regexp.MustCompile(`(?i)\b(?:[\w-]*(?:password|passwd|passphrase|secret|token|credentials?|apikey|accesskey|privatekey)[\w-]*|(?:[\w-]*[_-])?(?:pass(?:_hash)?|key|auth(?:orization)?)(?:[_-][\w-]*)?)\\*["']?\s*[:=]\s*`)

// redactKeyed removes the value after every key naming a secret. Where a
// value ends is found by reading it rather than by a pattern: a quoted
// value closes at the quote escaped as deeply as the one it opened with,
// so a quote inside the secret does not end it early, and nothing past
// the next delimiter is taken, so the next key in the same JSON is still
// found.
func redactKeyed(text string) string {
	var out strings.Builder
	for {
		found := keyed.FindStringIndex(text)
		if found == nil {
			out.WriteString(text)
			return out.String()
		}
		out.WriteString(text[:found[1]])
		out.WriteString("[removed]")
		rest := text[found[1]:]
		length := valueLength(rest)
		// Another key inside what was read as this value means the
		// reading may be wrong either way: in msg="invalid token:"
		// password="x" the quote after the first key is the message's
		// closing one, in {"token":null,"password":"x y"} a bare value
		// runs into the next field, and in password="my token: a b" the
		// key is part of the secret. So both are removed, through
		// whichever ends later.
		// Every key inside counts, until the span stops growing, and a
		// key's end is read against the whole text so that the spaces
		// after its separator are its own.
		for at := 0; at < length; {
			inner := keyed.FindStringIndex(rest[at:length])
			if inner == nil {
				break
			}
			whole := keyed.FindStringIndex(rest[at+inner[0]:])
			if whole == nil {
				break
			}
			end := at + inner[0] + whole[1]
			length = max(length, end+valueLength(rest[end:]))
			at = end
		}
		text = rest[length:]
	}
}

// quoteWindow is how far a quoted value is followed for its closing
// quote. Past it, the value ends with its line.
const quoteWindow = 4 << 10

// quoted says whether the value at the start of s opens with a quote,
// escaped or not.
func quoted(s string) bool {
	s = strings.TrimLeft(s, `\`)
	return s != "" && (s[0] == '"' || s[0] == '\'')
}

// valueLength is how much of s, which starts with a value, the value is.
func valueLength(s string) int {
	end := -1
	switch {
	case strings.HasPrefix(s, "[removed]"):
		// Already removed -- a report is redacted again when it is sent --
		// but what is joined to the marker goes all the same.
		end = len("[removed]")
	case quoted(s):
		depth := strings.IndexAny(s, `"'`)
		quote := s[depth]
		window := s[:min(len(s), quoteWindow)]
		for i := depth + 1; i < len(window) && end < 0; i++ {
			if window[i] != quote {
				continue
			}
			escapes := 0
			for j := i - 1; j > depth && window[j] == '\\'; j-- {
				escapes++
			}
			if escapes == depth {
				end = i + 1
			}
		}
		if end < 0 {
			// Not closed: the rest of the line is the value.
			if line := strings.IndexByte(s, '\n'); line >= 0 {
				return line
			}
			return len(s)
		}
	default:
		// A bare value runs to the next space, as it always has: a comma
		// or a bracket inside it is part of the secret.
		if space := strings.IndexAny(s, " \t\r\n"); space >= 0 {
			return space
		}
		return len(s)
	}
	// Whatever is joined to a closed value goes with it, up to a
	// delimiter: a stray quote inside a secret must not leave its tail.
	if stop := strings.IndexAny(s[end:], " \t\r\n,}]);"); stop >= 0 {
		return end + stop
	}
	return len(s)
}

// Clip cuts a section to its cap, keeping the end: the last lines of a log
// are the ones nearest what went wrong.
func Clip(text string, limit int) string {
	if limit <= 0 || len(text) <= limit {
		return text
	}
	const marker = "[earlier lines left out]\n"
	keep := limit - len(marker)
	if keep <= 0 {
		return marker[:limit]
	}
	cut := text[len(text)-keep:]
	// Do not cut in the middle of a UTF-8 character. Include the marker in
	// the cap so preparing an already-reviewed section cannot clip it again.
	for len(cut) > 0 && !utf8.RuneStart(cut[0]) {
		cut = cut[1:]
	}
	if at := strings.IndexByte(cut, '\n'); at >= 0 && at < len(cut)-1 {
		cut = cut[at+1:]
	}
	return marker + cut
}
