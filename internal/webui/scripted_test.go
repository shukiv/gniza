package webui_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shukiv/gniza/internal/answer"
	"github.com/shukiv/gniza/internal/job"
)

// postAs sends a form the way a script does, asking for data or not.
func postAs(t *testing.T, client *http.Client, path string, form url.Values, data bool) (*http.Response, []byte) {
	t.Helper()
	request, err := http.NewRequest(http.MethodPost, "http://ui"+path, strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if data {
		request.Header.Set("Accept", answer.Header)
	}
	resp, err := client.Do(request)
	if err != nil {
		t.Fatalf("POST %s: %v", path, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp, body
}

// TestAQueuedRestoreCanBeFollowed: a restore that leaves what it recovers
// on the server used to answer "Queued" and nothing else, so whoever asked
// for it, by hand or by script, had to go and look for where it went.
func TestAQueuedRestoreCanBeFollowed(t *testing.T) {
	client, _, engine := newUI(t)
	_, page := get(t, client, "/destinations")
	form := url.Values{
		"csrf": {csrfToken(t, page)}, "account": {"customer1"},
		"repository": {"repo-1"}, "snapshot": {"abc123"},
		"item": {"database"}, "name": {"customer1_wp"},
	}

	// A browser is sent back with the restore's id, and told where to look.
	resp, body := postAs(t, client, "/restore/items", form, false)
	if resp.StatusCode != http.StatusSeeOther || len(body) != 0 {
		t.Fatalf("a browser's form answered %d with %q", resp.StatusCode, body)
	}
	restores, err := engine.Store().Restores(10)
	if err != nil || len(restores) != 1 {
		t.Fatalf("restores = %+v (%v)", restores, err)
	}
	id := restores[0].ID
	location, err := url.Parse(resp.Header.Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	if location.Query().Get("restore") != id {
		t.Errorf("the redirect does not carry the restore: %s", location)
	}
	if !strings.Contains(location.Query().Get("msg"), "Logs → Restores") {
		t.Errorf("the message does not say where to look: %q", location.Query().Get("msg"))
	}

	// It runs, and leaves what it recovered to collect. An account has one
	// restore in flight at a time, so the next is asked for after this.
	dir := filepath.Join(engine.Settings().StagingRoot, "keep-items-customer1")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(dir, "items-customer1-database.tar")
	if err := os.WriteFile(archive, []byte("dump"), 0o600); err != nil {
		t.Fatal(err)
	}
	done := restores[0]
	done.Status, done.ArchivePath = job.StatusSuccess, archive
	if _, err := engine.Store().PutRestore(done); err != nil {
		t.Fatal(err)
	}

	// A script gets the same outcome as data, in the body of the same 303.
	resp, body = postAs(t, client, "/restore/items", form, true)
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("a script's form answered %d: %s", resp.StatusCode, body)
	}
	if got := resp.Header.Get("Content-Type"); !strings.HasPrefix(got, answer.Header) {
		t.Fatalf("a script's form answered %q: %s", got, body)
	}
	var outcome answer.Outcome
	if err := json.Unmarshal(body, &outcome); err != nil {
		t.Fatalf("the outcome is not data: %v: %s", err, body)
	}
	if outcome.Kind != "ok" || outcome.Restore == "" || outcome.Restore == id ||
		outcome.Location != resp.Header.Get("Location") {
		t.Errorf("outcome = %+v, Location %q", outcome, resp.Header.Get("Location"))
	}

	// Followed to its end: on the page the browser lands on, and in the
	// search a script polls.
	_, landed := get(t, client, "/restore?restore="+url.QueryEscape(id))
	for _, want := range []string{"The restore you just asked for", archive, "?p=download&amp;id=" + id} {
		if !strings.Contains(landed, want) {
			t.Errorf("the restore page does not show %q", want)
		}
	}
	_, polled := getJSON(t, client, "/logs?tab=restores&q="+url.QueryEscape(id))
	var logs struct {
		Restores []struct {
			ID          string
			Status      string
			ArchivePath string `json:"archive_path"`
			Collectable bool
		}
	}
	if err := json.Unmarshal(polled.Data, &logs); err != nil {
		t.Fatal(err)
	}
	if len(logs.Restores) != 1 || logs.Restores[0].ID != id || logs.Restores[0].Status != "success" ||
		logs.Restores[0].ArchivePath != archive || !logs.Restores[0].Collectable {
		t.Errorf("searching the logs for the restore found %+v", logs.Restores)
	}
}

// TestAFailedFormAnswersItsReasonAsData: the outcome of a refusal is in
// the body too, under the kind the page would have coloured it.
func TestAFailedFormAnswersItsReasonAsData(t *testing.T) {
	client, _, _ := newUI(t)
	_, page := get(t, client, "/destinations")
	resp, body := postAs(t, client, "/destinations/recovery/note",
		url.Values{"csrf": {csrfToken(t, page)}, "repository": {"no-such-repository"}}, true)
	var outcome answer.Outcome
	if err := json.Unmarshal(body, &outcome); err != nil {
		t.Fatalf("a refused form as data is not an outcome: %d %v: %s", resp.StatusCode, err, body)
	}
	if outcome.Kind != "error" || outcome.Message == "" || outcome.Restore != "" {
		t.Errorf("outcome = %+v", outcome)
	}
}

// TestAScriptedAddKeepsTheKeyOutOfItsAnswer: whatever answers a script is
// printed somewhere -- a terminal, a log, a transcript -- and the password
// to every backup in the repository went with it.
func TestAScriptedAddKeepsTheKeyOutOfItsAnswer(t *testing.T) {
	client, _, engine := newUI(t)
	add := func(name string, reveal bool) []byte {
		t.Helper()
		_, page := get(t, client, "/destinations")
		form := url.Values{
			"csrf": {csrfToken(t, page)}, "name": {name}, "type": {"local"},
			"root": {t.TempDir()}, "repo_path": {name},
		}
		if reveal {
			form.Set("reveal", "1")
		}
		resp, body := postAs(t, client, "/destinations/add", form, true)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("adding %s answered %d: %s", name, resp.StatusCode, body)
		}
		return body
	}
	type view struct {
		Revealed    *struct{ Password string }
		RevealedID  string
		JustCreated bool
	}
	read := func(body []byte) view {
		t.Helper()
		var page answer.Page
		var got view
		if err := json.Unmarshal(body, &page); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(page.Data, &got); err != nil {
			t.Fatal(err)
		}
		return got
	}

	quiet := add("scripted", false)
	got := read(quiet)
	if got.Revealed != nil || got.RevealedID == "" || !got.JustCreated {
		t.Errorf("a script's add answered %+v", got)
	}
	card, err := engine.Recovery(got.RevealedID)
	if err != nil {
		t.Fatal(err)
	}
	if card.Password == "" || strings.Contains(string(quiet), card.Password) {
		t.Error("the repository password is in a script's answer")
	}

	// The terminal shows the key, so it asks for it.
	if shown := read(add("terminal", true)); shown.Revealed == nil || shown.Revealed.Password == "" {
		t.Errorf("an add that asked for the key answered %+v", shown)
	}
}
