package i18n

import (
	"html/template"
	"regexp"
	"testing"
	"testing/fstest"
)

// Every file Weblate writes must load: a broken one is left out at run time
// rather than taking the pages down, so this is where it is caught.
func TestEveryLocaleFileLoads(t *testing.T) {
	for name, err := range Broken() {
		t.Errorf("%s: %v", name, err)
	}
	if got := Languages(); len(got) == 0 || got[0] != Default {
		t.Fatalf("Languages() = %v, want English first", got)
	}
}

// placeholder is anything in double braces. Only {{name}} exactly, with no
// spaces, is put in by T: anything else shows on the page as it is.
var placeholder = regexp.MustCompile(`\{\{([^}]*)\}\}`)

// A translation may only put in the values the English puts in. One with
// a misspelt {{acount}} would show the braces to the account holder.
func TestTranslationsUseOnlyTheValuesEnglishHas(t *testing.T) {
	words := current()
	english := words.catalogs[Default].words
	for _, code := range words.codes[1:] {
		for key, said := range words.catalogs[code].words {
			source, ok := english[key]
			if !ok {
				source = english[pluralBase(key)+"_other"]
			}
			allowed := map[string]bool{}
			for _, match := range placeholder.FindAllStringSubmatch(source, -1) {
				allowed[match[1]] = true
			}
			if pluralBase(key) != key {
				allowed["count"] = true
			}
			for _, match := range placeholder.FindAllStringSubmatch(said, -1) {
				if !allowed[match[1]] {
					t.Errorf("%s %s puts in {{%s}}, which the English does not have", code, key, match[1])
				}
			}
		}
	}
}

// A key ending in a plural suffix is read as a plural by Weblate, so one
// must be: its _other form has to be there. "select_one" for a button
// would be split into forms a language with only "other" never fills in.
func TestOnlyPluralsEndInAPluralSuffix(t *testing.T) {
	english := current().catalogs[Default].words
	for key := range english {
		if base := pluralBase(key); base != key {
			if _, ok := english[base+"_other"]; !ok {
				t.Errorf("%s ends like a plural form, and %s_other is not there", key, base)
			}
		}
	}
}

func pluralBase(key string) string {
	for _, form := range []string{"_zero", "_one", "_two", "_few", "_many", "_other"} {
		if len(key) > len(form) && key[len(key)-len(form):] == form {
			return key[:len(key)-len(form)]
		}
	}
	return key
}

// A second language, as Weblate would commit one: Dutch with one word
// missing, Brazilian Portuguese with only what differs from Portuguese,
// and Polish for plural forms English does not have.
func useTestLanguages(t *testing.T) {
	t.Helper()
	restore := Use(fstest.MapFS{
		"locales/en/test.json": {Data: []byte(`{
			"hello": "Hello, {{name}}",
			"only_english": "English only",
			"files_one": "{{count}} file",
			"files_other": "{{count}} files",
			"untranslated": "Source words"
		}`)},
		"locales/nl/test.json": {Data: []byte(`{
			"hello": "Hallo, {{name}}",
			"files_one": "{{count}} bestand",
			"files_other": "{{count}} bestanden",
			"untranslated": ""
		}`)},
		"locales/pt/test.json":    {Data: []byte(`{"hello": "Olá, {{name}}"}`)},
		"locales/pt_BR/test.json": {Data: []byte(`{"only_english": "Só em inglês"}`)},
		"locales/pl/test.json": {Data: []byte(`{
			"files_one": "{{count}} plik",
			"files_few": "{{count}} pliki",
			"files_many": "{{count}} plików",
			"files_other": "{{count}} pliku"
		}`)},
	})
	t.Cleanup(restore)
}

func TestWordsInTheLanguageAsked(t *testing.T) {
	useTestLanguages(t)
	for _, c := range []struct {
		lang, key string
		args      []any
		want      string
	}{
		{"nl", "test.hello", []any{"name", "Ana"}, "Hallo, Ana"},
		{"nl", "test.only_english", nil, "English only"},
		// Weblate writes a key nobody has translated as "".
		{"nl", "test.untranslated", nil, "Source words"},
		{"pt_BR", "test.hello", []any{"name", "Ana"}, "Olá, Ana"},
		{"pt_BR", "test.only_english", nil, "Só em inglês"},
		{"de", "test.hello", []any{"name", "Ana"}, "Hello, Ana"},
		{"nl", "test.nobody_has_this", nil, "test.nobody_has_this"},
		{"en", "test.files", []any{"count", 1}, "1 file"},
		{"en", "test.files", []any{"count", 0}, "0 files"},
		{"nl", "test.files", []any{"count", 3}, "3 bestanden"},
		{"pl", "test.files", []any{"count", 1}, "1 plik"},
		{"pl", "test.files", []any{"count", 3}, "3 pliki"},
		{"pl", "test.files", []any{"count", 5}, "5 plików"},
		{"pl", "test.files", []any{"count", 22}, "22 pliki"},
	} {
		if got := T(c.lang, c.key, c.args...); got != c.want {
			t.Errorf("T(%q, %q, %v) = %q, want %q", c.lang, c.key, c.args, got, c.want)
		}
	}
}

// The panel's setting comes first and the browser second, and the values
// are the ones panels really hold: DirectAdmin's "en", cPanel's "he",
// "es_es" and "pt_br", and cPanel's own "i_" locales, which name no
// language.
func TestMatchFollowsThePanelThenTheBrowser(t *testing.T) {
	useTestLanguages(t)
	for _, c := range []struct {
		preferences []string
		want        string
	}{
		{[]string{"nl"}, "nl"},
		{[]string{"nl-BE"}, "nl"},
		{[]string{"pt_br"}, "pt_BR"},
		{[]string{"pt"}, "pt"},
		{[]string{"en", "nl"}, "en"},
		{[]string{"", "nl"}, "nl"},
		{[]string{"he", "nl"}, "nl"},
		{[]string{"i_cpanel_snowmen", "nl"}, "nl"},
		{[]string{"i_en"}, "en"},
		{[]string{"fr-CH, fr;q=0.9, nl;q=0.8"}, "nl"},
		{[]string{"es_es"}, "en"},
		{nil, "en"},
	} {
		if got := Match(c.preferences...); got != c.want {
			t.Errorf("Match(%q) = %q, want %q", c.preferences, got, c.want)
		}
	}
}

func TestHTMLEscapesWhatATranslatorWrote(t *testing.T) {
	restore := Use(fstest.MapFS{
		"locales/en/test.json": {Data: []byte(`{"intro": "For {{account}} <i>now</i>", "n_one": "{{count}} <b>point</b>", "n_other": "{{count}} points"}`)},
	})
	defer restore()
	got := HTML("en", "test.intro", "account", template.HTML(`<b>bob</b>`))
	if want := template.HTML(`For <b>bob</b> &lt;i&gt;now&lt;/i&gt;`); got != want {
		t.Errorf("HTML with built markup = %q, want %q", got, want)
	}
	got = HTML("en", "test.intro", "account", `<script>x</script>`)
	if want := template.HTML(`For &lt;script&gt;x&lt;/script&gt; &lt;i&gt;now&lt;/i&gt;`); got != want {
		t.Errorf("HTML with a plain value = %q, want %q", got, want)
	}
	if got, want := HTML("en", "test.n", "count", 1), template.HTML(`1 &lt;b&gt;point&lt;/b&gt;`); got != want {
		t.Errorf("HTML plural = %q, want %q", got, want)
	}
}

func TestBrokenFilesAreNamedNotFatal(t *testing.T) {
	restore := Use(fstest.MapFS{
		"locales/en/test.json":      {Data: []byte(`{"a": "A"}`)},
		"locales/nl/test.json":      {Data: []byte(`{"a": `)},
		"locales/nl/other.json":     {Data: []byte(`{"b": ["not", "words"]}`)},
		"locales/not a code/x.json": {Data: []byte(`{}`)},
	})
	defer restore()
	broken := Broken()
	for _, name := range []string{"nl/test.json", "nl/other.json", "not a code"} {
		if broken[name] == nil {
			t.Errorf("%s not reported broken: %v", name, broken)
		}
	}
	if got := T("nl", "test.a"); got != "A" {
		t.Errorf("T falls back past a broken file = %q, want A", got)
	}
}

func TestDirection(t *testing.T) {
	for lang, want := range map[string]string{"he": "rtl", "ar": "rtl", "fa_IR": "rtl", "en": "ltr", "nl": "ltr"} {
		if got := Dir(lang); got != want {
			t.Errorf("Dir(%q) = %q, want %q", lang, got, want)
		}
	}
	if got := HTMLLang("pt_BR"); got != "pt-BR" {
		t.Errorf("HTMLLang(pt_BR) = %q", got)
	}
}
