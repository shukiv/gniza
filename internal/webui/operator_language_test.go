package webui_test

import (
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/shukiv/gniza/internal/answer"
	"github.com/shukiv/gniza/internal/webui"
)

// The operator reads the language chosen in Settings; without a choice,
// the browser's; without either, English. The terminal's view of the same
// page stays English whatever was chosen.
func TestTheOperatorsPagesSpeakTheirChosenLanguage(t *testing.T) {
	webui.UseEnglishAndForTest(t, map[string]string{
		"nl/admin.json":  `{"title": {"overview": "Overzicht"}, "layout": {"overview": "Overzicht"}}`,
		"nl/common.json": `{"language_name": "Nederlands"}`,
	})
	client, _, engine := newUI(t)
	// The pages a panel frames carry no <title>; the menu speaks the same words.
	title := func(browser string) string {
		t.Helper()
		request, err := http.NewRequest(http.MethodGet, "http://ui/", nil)
		if err != nil {
			t.Fatal(err)
		}
		if browser != "" {
			request.Header.Set("Accept-Language", browser)
		}
		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		body, _ := io.ReadAll(response.Body)
		page := string(body)
		switch {
		case strings.Contains(page, `aria-label="Overzicht"`):
			return "Overzicht"
		case strings.Contains(page, `aria-label="Overview"`):
			return "Overview"
		}
		t.Fatalf("the menu has no overview: %.300s", page)
		return ""
	}
	choose := func(language string) {
		t.Helper()
		settings, err := engine.Store().Settings()
		if err != nil {
			t.Fatal(err)
		}
		settings.Language = language
		if err := engine.Store().SaveSettings(settings); err != nil {
			t.Fatal(err)
		}
	}

	if got := title(""); got != "Overview" {
		t.Errorf("with nothing chosen and no browser language the title is %q", got)
	}
	if got := title("nl-BE,nl;q=0.9,en;q=0.5"); got != "Overzicht" {
		t.Errorf("a Dutch browser reads %q", got)
	}
	choose("en")
	if got := title("nl"); got != "Overview" {
		t.Errorf("English chosen in Settings, a Dutch browser reads %q", got)
	}
	choose("nl")
	if got := title(""); got != "Overzicht" {
		t.Errorf("Dutch chosen in Settings reads %q", got)
	}

	request, err := http.NewRequest(http.MethodGet, "http://ui/", nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Accept", answer.Header)
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var data answer.Page
	if err := json.NewDecoder(response.Body).Decode(&data); err != nil {
		t.Fatal(err)
	}
	if data.Title != "Overview" {
		t.Errorf("the terminal's view of the page is titled %q", data.Title)
	}

	_, page := get(t, client, "/settings")
	if !strings.Contains(page, `<option value="nl" lang="nl" selected>Nederlands</option>`) {
		t.Errorf("the settings page does not offer Dutch by its own name, chosen: %s", lineWith(page, `value="nl"`))
	}
}

// Settings stores only a language Gniza has words for, and an empty
// choice, which hands the pages back to the browser.
func TestSettingsStoresOnlyALanguageWithWords(t *testing.T) {
	webui.UseEnglishAndForTest(t, map[string]string{
		"nl/common.json": `{"language_name": "Nederlands"}`,
	})
	client, _, engine := newUI(t)
	stored := func() string {
		t.Helper()
		settings, err := engine.Store().Settings()
		if err != nil {
			t.Fatal(err)
		}
		return settings.Language
	}

	_, page := get(t, client, "/settings")
	form := map[string][]string{"csrf": {csrfToken(t, page)}, "language": {"nl"}}
	post(t, client, "/settings/save", form)
	if got := stored(); got != "nl" {
		t.Fatalf("choosing Dutch stored %q", got)
	}

	form["language"] = []string{"xx-pirate"}
	post(t, client, "/settings/save", form)
	if got := stored(); got != "nl" {
		t.Errorf("a language with no words replaced the choice with %q", got)
	}

	// Another form's save, without the field, keeps the choice.
	post(t, client, "/settings/save", map[string][]string{"csrf": form["csrf"], "log_level": {"info"}})
	if got := stored(); got != "nl" {
		t.Errorf("a save without the field replaced the choice with %q", got)
	}

	form["language"] = []string{""}
	post(t, client, "/settings/save", form)
	if got := stored(); got != "" {
		t.Errorf("following the browser stored %q", got)
	}
}

// With the files Gniza ships, every page renders for a Dutch browser, and
// Settings offers each language its translators have named, by that name.
func TestTheShippedLanguagesOnTheOperatorsPages(t *testing.T) {
	untranslated := regexp.MustCompile(`\b(admin|common)\.[a-z_]+\.[a-z_.]+`)
	client, _, _ := newUI(t)
	for _, path := range []string{"/", "/destinations", "/schedule", "/accounts",
		"/restore", "/jobs", "/settings", "/logs"} {
		request, err := http.NewRequest(http.MethodGet, "http://ui"+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Accept-Language", "nl-NL,nl;q=0.9")
		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(response.Body)
		response.Body.Close()
		if response.StatusCode != http.StatusOK {
			t.Errorf("GET %s as a Dutch browser = %d", path, response.StatusCode)
		}
		if key := untranslated.FindString(string(body)); key != "" {
			t.Errorf("GET %s as a Dutch browser shows the key %q", path, key)
		}
	}
	_, page := get(t, client, "/settings")
	// Weblate's translators named Dutch on 2026-12-17, first as "Engels":
	// the word for the English source string, not their language's name.
	if !strings.Contains(page, `value="nl" lang="nl" >Nederlands</option>`) {
		t.Errorf("Settings does not offer Dutch by its own name: %s", lineWith(page, `value="nl"`))
	}
	if !strings.Contains(page, `value="en" lang="en"`) {
		t.Errorf("Settings does not offer English: %s", lineWith(page, `name="language"`))
	}
}

func lineWith(body, containing string) string {
	for _, line := range strings.Split(body, "\n") {
		if strings.Contains(line, containing) {
			return strings.TrimSpace(line)
		}
	}
	return ""
}
