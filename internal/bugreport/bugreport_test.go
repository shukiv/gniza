package bugreport

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

// A report becomes an issue anybody may read, and the one section that is
// copied rather than built is the service log. Whatever a log line carries,
// a credential must not leave the server in it.
func TestNothingSecretSurvivesRedaction(t *testing.T) {
	log := strings.Join([]string{
		`level=INFO msg="opened" password=hunter2 account=c1`,
		`RESTIC_PASSWORD=correct-horse-battery`,
		`Authorization: Bearer ghs_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaa`,
		`sftp://backups:s3cr3t@vault.example.com/srv`,
		`token: ghp_bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb`,
		"-----BEGIN OPENSSH PRIVATE KEY-----\nb3BlbnNzaA\n-----END OPENSSH PRIVATE KEY-----",
		`Authorization: Bearer dG9rZW4xMjM0NTY=`,
		`password: c2VjcmV0cGFzcw==`,
		`rest:https://user:pa=ss@host/repo`,
		`repo_password=hunter3 secret_key=hunter4 api_key: hunter5 passphrase: hunter6`,
		`{"password":"hunter7"} password="correct staple battery"`,
		`Post "https://api.telegram.org/bot123456789:AAHsecretBotTokenValue_xyz/sendMessage": dial tcp: timeout`,
		"private_key: -----BEGIN OPENSSH PRIVATE KEY-----\nc2VjcmV0a2V5Ym9keQ\n-----END OPENSSH PRIVATE KEY-----",
		`Authorization: Basic dXNlcjpwYXNzd29yZA==`,
		`accessToken=k01 apiKey: k02 SecretAccessKey=k03 clientSecret=k04 PGPASSWORD=k05 dbpassword=k06 repo_pass=k07 x-api-key: k08`,
		`{"password":"j1","secret":"j2 j3"}`,
		`msg="invalid token:" password="m1" password="m2"cd`,
		"password=\"n1\nn2\" after",
		`password=u1,u2;u3)u4]u5}u6 password=ghp_aaaaaaaaaaaaaaaaaaaa-u7`,
		`msg="bad token: x" password="v1" after`,
		`{"token":null,"password":"w1 w2"} msg="invalid token:" attr=1 password="w3 w4"`,
		`password="my token: y1 y2 y3" password=Ab$y4-token=y5`,
		`{"token":null,"secret":null,"password":"z1 z2"} {"token":null,"password": "z3 z4"}`,
		`msg="invalid token:" password=a secret="z5 z6" password=x,token: z7`,
		`{"token":null,"password" : "z8 z9"} password=x,token : z10`,
		`domainkey=example.com passed: 12 author=jo`,
		`msg="backup finished" account=c1 status=success`,
	}, "\n")

	safe := Redact(log)
	for _, leaked := range []string{
		"hunter2", "correct-horse-battery", "ghs_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		"s3cr3t", "ghp_bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", "b3BlbnNzaA",
		"dG9rZW4xMjM0NTY", "c2VjcmV0cGFzcw", "pa=ss", "hunter3", "hunter4", "hunter5",
		"hunter6", "hunter7", "staple", "AAHsecretBotTokenValue_xyz", "c2VjcmV0a2V5Ym9keQ", "dXNlcjpwYXNzd29yZA",
		"j1", "j2", "j3", "u1", "u2", "u3", "u4", "u5", "u6", "u7", "v1", "w1", "w2", "w3", "w4", "y1", "y2", "y3", "y4", "y5", "z1", "z2", "z3", "z4", "z5", "z6", "z7", "z8", "z9", "z10", "m1", "m2", "cd", "n1", "n2", "k01", "k02", "k03", "k04", "k05", "k06", "k07", "k08",
	} {
		if strings.Contains(safe, leaked) {
			t.Errorf("%q survived redaction:\n%s", leaked, safe)
		}
	}
	// What is left has to still be readable, or nobody can act on it.
	if !strings.Contains(safe, `account=c1 status=success`) ||
		!strings.Contains(safe, `domainkey=example.com passed: 12 author=jo`) {
		t.Errorf("redaction ate the log:\n%s", safe)
	}
}

// A journal that has been shouting for a week must not become a report
// nobody reads. The end is what matters: it is nearest what went wrong.
func TestALongSectionKeepsItsEnd(t *testing.T) {
	long := strings.Repeat("an old line that does not matter\n", 500) + "the last thing that happened\n"
	clipped := Clip(long, 200)
	if len(clipped) > 300 {
		t.Errorf("clipped to %d bytes", len(clipped))
	}
	if !strings.Contains(clipped, "the last thing that happened") {
		t.Error("the end was cut instead of the beginning")
	}
	if !strings.Contains(clipped, "earlier lines left out") {
		t.Error("the report does not say that something was left out")
	}
	if short := Clip("two lines\nonly\n", 200); short != "two lines\nonly\n" {
		t.Errorf("a short section was touched: %q", short)
	}
}

func TestTheReportCarriesEverySection(t *testing.T) {
	report := Report{
		Subject: "A restore failed",
		Body:    "It said success and the account was not there.",
		Sections: []Section{
			{Title: "Versions and environment", Text: "gniza 0.1.0"},
			{Title: "Empty", Text: "  "},
			{Title: "Service log", Text: "msg=\"restore finished\""},
		},
	}
	markdown := report.Markdown()
	for _, want := range []string{
		"It said success", "### Versions and environment", "gniza 0.1.0",
		"### Service log", "Reported from Gniza on",
	} {
		if !strings.Contains(markdown, want) {
			t.Errorf("the report does not carry %q:\n%s", want, markdown)
		}
	}
	if strings.Contains(markdown, "### Empty") {
		t.Error("a section with nothing in it was written out anyway")
	}
}

// A bug report is handed to the local mail server, so the message is built
// here. A header takes whatever an operator typed into the subject, and a
// log line can be anything at all.
func TestTheMessageCannotBeUsedToWriteHeaders(t *testing.T) {
	dir := t.TempDir()
	saved := filepath.Join(dir, "message")
	fake := filepath.Join(dir, "sendmail")
	// A sendmail that keeps what it was given.
	script := "#!/bin/sh\ncat > " + saved + "\n"
	if err := os.WriteFile(fake, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}

	err := Mail(context.Background(), fake, "gniza@host.example.com", "maintainer@example.com",
		"Restore failed\r\nBcc: somebody@elsewhere.example",
		"a line\n.\nafter the dot\n")
	if err != nil {
		t.Fatalf("Mail: %v", err)
	}
	written, err := os.ReadFile(saved)
	if err != nil {
		t.Fatal(err)
	}
	message := string(written)

	headers, body, found := strings.Cut(message, "\r\n\r\n")
	if !found {
		t.Fatalf("no body:\n%s", message)
	}
	for _, line := range strings.Split(headers, "\r\n") {
		if strings.HasPrefix(strings.ToLower(line), "bcc:") {
			t.Errorf("a subject wrote a header of its own:\n%s", headers)
		}
	}
	if strings.Count(headers, "Subject:") != 1 {
		t.Errorf("the subject did not stay one header:\n%s", headers)
	}
	if !strings.Contains(headers, "To: maintainer@example.com") {
		t.Errorf("headers = %q", headers)
	}
	// A lone dot ends a message. The line after it has to survive.
	if !strings.Contains(body, "after the dot") {
		t.Errorf("the body was cut at a dot:\n%q", body)
	}
}

func TestOnlyAnAddressIsAccepted(t *testing.T) {
	for _, bad := range []string{
		"", "nobody", "nobody@", "@example.com", "a@b",
		"someone@example.com\r\nBcc: else@example.com",
		"someone@example.com, other@example.com",
		"<someone@example.com>", "a b@example.com",
	} {
		if err := UsableAddress(bad); err == nil {
			t.Errorf("%q was accepted as an address", bad)
		}
	}
	for _, good := range []string{
		"someone@example.com", "first.last+tag@sub.example.co.uk",
	} {
		if err := UsableAddress(good); err != nil {
			t.Errorf("%q was refused: %v", good, err)
		}
	}
}

func TestSafeReportRemainsTheSameDuringPreviewAndDownload(t *testing.T) {
	report := Report{Subject: "Failure", Body: "password=redact-me", Sections: []Section{
		{Title: "Single long line", Text: strings.Repeat("א", MaxSectionBytes)},
		{Title: "Long log", Text: strings.Repeat("an earlier log line\n", MaxSectionBytes)},
	}}
	safe := report.Safe()
	if !reflect.DeepEqual(safe, safe.Safe()) {
		t.Fatal("preparing a reviewed report changed its content")
	}
	if strings.Contains(safe.Body, "redact-me") {
		t.Fatal("the operator's own text was not redacted")
	}
	for _, section := range safe.Sections {
		if len(section.Text) > MaxSectionBytes || !utf8.ValidString(section.Text) {
			t.Fatal("diagnostic section exceeds its cap or splits a UTF-8 character")
		}
	}
}

// TestAReportIsRefusedHereRatherThanOnTheForm covers the limits the public
// form imposes. Nothing this program sends enforces them any more, so this
// is the only place a too-long or multi-line subject is caught before an
// operator carries it there and is turned away.
func TestAReportIsRefusedHereRatherThanOnTheForm(t *testing.T) {
	for name, report := range map[string]Report{
		"no subject":       {Body: "something"},
		"no body":          {Subject: "something"},
		"subject too long": {Subject: strings.Repeat("x", 256), Body: "something"},
		"subject wrapped":  {Subject: "two\nlines", Body: "something"},
		"body too long":    {Subject: "one line", Body: strings.Repeat("x", 20001)},
	} {
		if err := report.Validate(); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if err := (Report{Subject: "One line", Body: "What happened"}).Validate(); err != nil {
		t.Errorf("a usable report was refused: %v", err)
	}
}

// TestASecretQuotedByTheLoggerIsRemoved: the service log is slog's text
// form, which escapes the quotes inside a value. A JSON error or a quoted
// pair logged as a value has to lose its secret all the same.
func TestASecretQuotedByTheLoggerIsRemoved(t *testing.T) {
	var journal bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&journal, nil))
	logger.Error("restic said", "error", `{"password":"hunter8","code":1}`)
	logger.Error("login", "detail", `password="two words" user=c1`)
	logger.Error("header", "detail", `token='single9'`)
	logger.Error("odd", "error", `{"password":"q1\"q2"}`, "more", `secret=b1\b2`, "last", `key='s1'x'`)
	logger.Error("pair", "error", `{"password":"p1","secret":"p2 p3","code":7}`)
	logger.Error("spaced", "error", `{"password":"r1\" r2"}`)
	logger.Error("null", "error", `{"token":null,"password":"x1 x2"}`)

	safe := Redact(journal.String())
	for _, leaked := range []string{"hunter8", "two words", "words", "single9", "q1", "q2", "b1", "b2", "s1",
		"p1", "p2", "p3", "r1", "r2", "x1", "x2"} {
		if strings.Contains(safe, leaked) {
			t.Errorf("%q survived redaction:\n%s", leaked, safe)
		}
	}
	if !strings.Contains(safe, "user=c1") || !strings.Contains(safe, `code\":7`) {
		t.Errorf("redaction ate more than the secret:\n%s", safe)
	}
}
