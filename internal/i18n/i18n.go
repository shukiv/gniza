// Package i18n puts Gniza's words in the language of whoever reads them.
//
// The words live in locales/<code>/<area>.json -- one directory per
// language, one file per part of the program: common (words every page
// uses), user (the account holder's pages), admin (the operator's pages),
// messages (what the service says back) and tui (the terminal). They are
// in the i18next JSON v4 shape that Weblate, where Gniza is translated,
// reads and writes: nested objects whose leaves are the
// words, a key's plural forms as key_one, key_other and so on, and a
// value's place as {{name}}. A key is its area and its path:
// "user.home.title" is home.title in user.json. English, locales/en, is
// the source: every key has its words there, and a language that lacks a
// key falls back to them. Codes are Weblate's "linux" style -- pt_BR,
// zh_Hans.
//
// The files are compiled into the binary, so a release carries every
// translation finished before it was built.
package i18n

import (
	"embed"
	"encoding/json"
	"fmt"
	"html/template"
	"io/fs"
	"path"
	"sort"
	"strings"
	"sync/atomic"

	"golang.org/x/text/feature/plural"
	"golang.org/x/text/language"
)

//go:embed locales/*/*.json
var files embed.FS

// Default is the source language, and what anybody gets when nothing they
// asked for has been translated.
const Default = "en"

type catalog struct {
	tag   language.Tag
	words map[string]string
}

// set is every language's words, as read from one tree of files.
type set struct {
	catalogs map[string]catalog
	codes    []string // Default first, then the rest in order
	matcher  language.Matcher
	broken   map[string]error
}

var loaded atomic.Pointer[set]

func current() *set {
	if words := loaded.Load(); words != nil {
		return words
	}
	loaded.CompareAndSwap(nil, build(files))
	return loaded.Load()
}

// Use reads the words from fsys instead of the ones compiled in, laid out
// the same way under locales/, until the returned function puts them back.
// It is for tests: a second language has to be exercised before Weblate
// commits one.
func Use(fsys fs.FS) (restore func()) {
	before := loaded.Swap(build(fsys))
	return func() { loaded.Store(before) }
}

func build(fsys fs.FS) *set {
	words := &set{catalogs: map[string]catalog{}, broken: map[string]error{}}
	languages, _ := fs.ReadDir(fsys, "locales")
	for _, dir := range languages {
		code := dir.Name()
		if !dir.IsDir() {
			continue
		}
		tag, err := language.Parse(strings.ReplaceAll(code, "_", "-"))
		if err != nil {
			words.broken[code] = fmt.Errorf("i18n: %s is not a language code: %w", code, err)
			continue
		}
		c := catalog{tag: tag, words: map[string]string{}}
		areas, _ := fs.ReadDir(fsys, path.Join("locales", code))
		for _, area := range areas {
			name, isJSON := strings.CutSuffix(area.Name(), ".json")
			if !isJSON {
				continue
			}
			if err := read(fsys, c.words, name, path.Join("locales", code, area.Name())); err != nil {
				// A file Weblate cannot have written is left out rather
				// than taking the interface down; a test refuses it first.
				words.broken[code+"/"+area.Name()] = err
			}
		}
		words.catalogs[code] = c
	}
	for code := range words.catalogs {
		if code != Default {
			words.codes = append(words.codes, code)
		}
	}
	sort.Strings(words.codes)
	words.codes = append([]string{Default}, words.codes...)
	tags := make([]language.Tag, len(words.codes))
	for i, code := range words.codes {
		tags[i] = tagOf(code)
	}
	words.matcher = language.NewMatcher(tags)
	return words
}

// read flattens one area's file into dotted keys under the area's name.
func read(fsys fs.FS, words map[string]string, area, name string) error {
	body, err := fs.ReadFile(fsys, name)
	if err != nil {
		return err
	}
	var tree map[string]any
	if err := json.Unmarshal(body, &tree); err != nil {
		return fmt.Errorf("i18n: %s: %w", name, err)
	}
	if err := flatten(words, area, tree); err != nil {
		return fmt.Errorf("i18n: %s: %w", name, err)
	}
	return nil
}

func flatten(words map[string]string, prefix string, tree map[string]any) error {
	for key, value := range tree {
		if prefix != "" {
			key = prefix + "." + key
		}
		switch value := value.(type) {
		case string:
			words[key] = value
		case map[string]any:
			if err := flatten(words, key, value); err != nil {
				return err
			}
		default:
			return fmt.Errorf("%s is neither words nor a group of them", key)
		}
	}
	return nil
}

func tagOf(code string) language.Tag {
	return language.Make(strings.ReplaceAll(code, "_", "-"))
}

// Languages are the codes there are words for, English first.
func Languages() []string {
	return append([]string(nil), current().codes...)
}

// Name is a language's name in that language -- "Nederlands" for nl -- as
// its own translators gave it, or its code until they have.
func Name(code string) string {
	if said, ok := current().catalogs[code].words["common.language_name"]; ok && said != "" {
		return said
	}
	return code
}

// Has reports whether key has words in English, as itself or as plural
// forms.
func Has(key string) bool {
	words := current().catalogs[Default].words
	if _, ok := words[key]; ok {
		return true
	}
	_, ok := words[key+"_other"]
	return ok
}

// Match picks the language for somebody from what they are known to
// prefer, most trusted first: a panel's language setting ("nl", "pt_br"),
// or a browser's Accept-Language header. The first one with words wins;
// English when none has any.
func Match(preferences ...string) string {
	words := current()
	for _, preference := range preferences {
		preference = strings.TrimSpace(strings.ReplaceAll(preference, "_", "-"))
		if preference == "" {
			continue
		}
		wanted, _, err := language.ParseAcceptLanguage(preference)
		if err != nil || len(wanted) == 0 {
			continue
		}
		_, index, confidence := words.matcher.Match(wanted...)
		if confidence != language.No {
			return words.codes[index]
		}
	}
	return Default
}

// T is key's words in lang, with values put in place: args are name,
// value pairs, and {{name}} in the words becomes the value. A "count"
// value chooses among the key's plural forms by lang's own rules. A
// language that lacks the key falls back to its base language, then to
// English; a key nobody has words for is returned as itself, so that it
// shows rather than leaving a hole.
func T(lang, key string, args ...any) string {
	return fill(pick(lang, key, args), args)
}

// pick is key's words in lang, the plural form chosen, before any value is
// put in place.
func pick(lang, key string, args []any) string {
	words := current()
	count, counted := countOf(args)
	for _, code := range fallbacks(lang) {
		c, ok := words.catalogs[code]
		if !ok {
			continue
		}
		if said, ok := c.lookup(key, count, counted); ok {
			return said
		}
	}
	return key
}

func (c catalog) lookup(key string, count int, counted bool) (string, bool) {
	if counted {
		if words, ok := c.words[key+"_"+form(c.tag, count)]; ok && words != "" {
			return words, true
		}
		if words, ok := c.words[key+"_other"]; ok && words != "" {
			return words, true
		}
	}
	// Weblate writes a key nobody has translated yet as an empty string.
	words, ok := c.words[key]
	return words, ok && words != ""
}

func fallbacks(lang string) []string {
	chain := []string{lang}
	if base, _, found := strings.Cut(lang, "_"); found {
		chain = append(chain, base)
	}
	return append(chain, Default)
}

// form is the CLDR plural category of n in tag's language, as i18next
// names it in a key's suffix.
func form(tag language.Tag, n int) string {
	if n < 0 {
		n = -n
	}
	switch plural.Cardinal.MatchPlural(tag, n, 0, 0, 0, 0) {
	case plural.Zero:
		return "zero"
	case plural.One:
		return "one"
	case plural.Two:
		return "two"
	case plural.Few:
		return "few"
	case plural.Many:
		return "many"
	default:
		return "other"
	}
}

func countOf(args []any) (int, bool) {
	for i := 0; i+1 < len(args); i += 2 {
		if name, _ := args[i].(string); name == "count" {
			switch n := args[i+1].(type) {
			case int:
				return n, true
			case int64:
				return int(n), true
			case uint64:
				return int(n), true
			}
		}
	}
	return 0, false
}

func fill(words string, args []any) string {
	if len(args) < 2 || !strings.Contains(words, "{{") {
		return words
	}
	pairs := make([]string, 0, len(args))
	for i := 0; i+1 < len(args); i += 2 {
		name, _ := args[i].(string)
		pairs = append(pairs, "{{"+name+"}}", fmt.Sprint(args[i+1]))
	}
	return strings.NewReplacer(pairs...).Replace(words)
}

// Broken names the locale files that could not be read, for a test.
func Broken() map[string]error {
	return current().broken
}

// HTML is T's words for an HTML page. The words are text, escaped like any
// other: a translation comes from anybody who signs up to translate, so
// nothing in it is ever markup. A value is escaped as well, unless it is
// already template.HTML -- a name in bold, a folder in the code face --
// which the program built and the translation only puts in its place.
func HTML(lang, key string, args ...any) template.HTML {
	values := make([]any, len(args))
	for i, arg := range args {
		if i%2 == 1 {
			if built, ok := arg.(template.HTML); ok {
				arg = string(built)
			} else {
				arg = template.HTMLEscapeString(fmt.Sprint(arg))
			}
		}
		values[i] = arg
	}
	return template.HTML(fill(template.HTMLEscapeString(pick(lang, key, args)), values)) //nolint:gosec // every part escaped above
}

// rightToLeft are the languages written right to left that Gniza could
// plausibly be translated into.
var rightToLeft = map[string]bool{"ar": true, "fa": true, "he": true, "ur": true, "yi": true}

// Dir is the direction lang is written in, as HTML's dir attribute takes
// it.
func Dir(lang string) string {
	base, _, _ := strings.Cut(lang, "_")
	if rightToLeft[base] {
		return "rtl"
	}
	return "ltr"
}

// HTMLLang is lang as HTML's lang attribute takes it: pt-BR, not pt_BR.
func HTMLLang(lang string) string { return strings.ReplaceAll(lang, "_", "-") }
