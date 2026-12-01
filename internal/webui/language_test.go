package webui

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/shukiv/gniza/internal/granular"
	"github.com/shukiv/gniza/internal/i18n"
	"github.com/shukiv/gniza/internal/job"
)

// Every key a page or a handler names must have English words: a key with
// none shows itself to the account holder, as "user.home.choose".
func TestEveryKeyThePagesNameHasWords(t *testing.T) {
	quoted := regexp.MustCompile(`"((?:user|common|admin|messages|tui)\.[a-z_.]*)"`)
	check := func(file string, body []byte) {
		for _, match := range quoted.FindAllSubmatch(body, -1) {
			key := string(match[1])
			// A key built at run time ends in a dot here: "user.kind."+kind.
			// TestEveryKindAndOutcomeHasWords covers those.
			if strings.HasSuffix(key, ".") {
				continue
			}
			if !i18n.Has(key) {
				t.Errorf("%s names %q, which has no English words", file, key)
			}
		}
	}
	entries, err := templateFS.ReadDir("templates")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		body, err := templateFS.ReadFile("templates/" + entry.Name())
		if err != nil {
			t.Fatal(err)
		}
		check(entry.Name(), body)
	}
	for _, dir := range []string{".", "../directadmin", "../cpanel"} {
		files, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil {
			t.Fatal(err)
		}
		for _, file := range files {
			if strings.HasSuffix(file, "_test.go") {
				continue
			}
			body, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			check(file, body)
		}
	}
}

// The keys built from a kind or a run's outcome are not in the source as
// they are looked up, so each is asked for here. A miss comes back as the
// key itself.
func TestEveryKindAndOutcomeHasWords(t *testing.T) {
	looksLikeKey := regexp.MustCompile(`^(user|common)\.`)
	kinds := append([]granular.Kind{userKindAccount}, granular.Kinds...)
	for _, puts := range []bool{true, false} {
		for _, kind := range kinds {
			view := userView{Lang: i18n.Default, Kind: kind, Panel: "cPanel", PutsBack: puts}
			for what, said := range map[string]string{
				"KindTitle":       view.KindTitle(kind),
				"KindDescription": view.KindDescription(kind),
				"PutBackLabel":    view.PutBackLabel(),
				"PutBackNote":     view.PutBackNote(),
				"ItemsNote":       view.ItemsNote(),
				"ItemsEmpty":      view.ItemsEmpty(),
				"Here":            view.Here(),
			} {
				if said == "" || looksLikeKey.MatchString(said) {
					t.Errorf("%s(%s) = %q", what, kind, said)
				}
			}
		}
	}
	for _, status := range []job.Status{job.StatusFailed, job.StatusRunning, job.StatusPending,
		job.StatusPartialSuccess, job.StatusSuccess} {
		for _, missing := range [][]string{nil, {"database shop"}} {
			row := userBackupRow{Status: status, Missing: missing}
			if !i18n.Has(row.OutcomeKey()) {
				t.Errorf("%s run's outcome %q has no words", status, row.OutcomeKey())
			}
		}
	}
	if got := joinAnd(i18n.Default, []string{"Files", "Mail", "Databases"}); got != "Files, Mail and Databases" {
		t.Errorf("joinAnd = %q", got)
	}
}

// An account whose panel is set to Dutch reads the page in Dutch, falls
// back to English for what nobody has translated yet, and a translator's
// markup reaches the page as text. The same server then draws the next
// account's page in English: each language is a copy of its own.
func TestTheAccountPageSpeaksThePanelsLanguage(t *testing.T) {
	useEnglishAnd(t, map[string]string{
		"nl/user.json": `{
			"layout": {"overview": "Overzicht"},
			"home": {"choose": "Kies een herstelpunt <script>x</script>"}
		}`,
		"nl/common.json": `{"run": {"success": "Gelukt"}}`,
	})

	server, err := New(nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	draw := func(language string) string {
		t.Helper()
		server.facts = &panelFacts{language: language, putsBack: true}
		request := httptest.NewRequest(http.MethodGet, "/", nil)
		request = request.WithContext(context.WithValue(request.Context(), accountKey{}, "studio"))
		view := server.userViewFor(request)
		view.TotalPoints = 2
		response := httptest.NewRecorder()
		server.renderUser(response, request, "user_home.html", view)
		if response.Code != http.StatusOK {
			t.Fatalf("render in %q = %d: %s", language, response.Code, response.Body.String())
		}
		return response.Body.String()
	}

	dutch := draw("nl")
	for _, want := range []string{`lang="nl"`, "Overzicht", "Kies een herstelpunt &lt;script&gt;x&lt;/script&gt;",
		"Available restore points"} {
		if !strings.Contains(dutch, want) {
			t.Errorf("the Dutch page is missing %q", want)
		}
	}
	if strings.Contains(dutch, "<script>x</script>") {
		t.Error("a translation's markup reached the page as markup")
	}

	english := draw("en")
	for _, want := range []string{`lang="en"`, ">Overview<", "Choose a restore point"} {
		if !strings.Contains(english, want) {
			t.Errorf("the English page after a Dutch one is missing %q", want)
		}
	}
	if strings.Contains(english, "Overzicht") {
		t.Error("the English page speaks Dutch")
	}
}

// useEnglishAnd has the pages speak the real English and, beside it, the
// test's own files -- "nl/admin.json" and so on -- until the test ends.
func useEnglishAnd(t *testing.T, files map[string]string) {
	t.Helper()
	locales := fstest.MapFS{}
	english, err := filepath.Glob(filepath.Join("..", "i18n", "locales", "en", "*.json"))
	if err != nil || len(english) == 0 {
		t.Fatalf("no English to start from: %v", err)
	}
	for _, file := range english {
		body, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		locales["locales/en/"+filepath.Base(file)] = &fstest.MapFile{Data: body}
	}
	for name, body := range files {
		locales["locales/"+name] = &fstest.MapFile{Data: []byte(body)}
	}
	t.Cleanup(i18n.Use(locales))
}
