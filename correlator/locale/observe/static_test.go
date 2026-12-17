package observe

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

const browserHead = `{"recorder":"locale-keys","version":2,"runtime":"browser"}`

func writeTree(t *testing.T, files map[string]string) string {
	t.Helper()

	root := t.TempDir()

	for p, text := range files {
		full := filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(full, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	return root
}

var staticCatalogs = map[string]string{
	"web/locales/en/home.json": `{"card": {"inMinutes_one": "In {{count}} minute", "inMinutes_other": "In {{count}} minutes", "inHours_one": "In an hour", "inHours_other": "In {{count}} hours"},
		"status": {"open": "Open", "closed": "Closed"}, "title": "Welcome", "lucky": {"a": "A", "b": "B"}}`,
	"web/locales/en/host.json": `{"title": "Host", "tabs": {"names": {"basics": "Basics"}}}`,
	"web/locales/de/home.json": `{"title": "Willkommen"}`,
}

func staticObserve(t *testing.T, root, module string, extra ...string) (Answer, error) {
	t.Helper()

	d := t.TempDir()

	lines := append([]string{browserHead, `{"c":"web/locales","load":true}`, `{"m":"` + module + `"}`}, extra...)
	part(t, filepath.Join(d, "s"), "locale-keys.browser-1-1.jsonl", append(lines, end)...)

	claims := []string{"web/locales/en/home.json", "web/locales/en/host.json", "web/locales/de/home.json"}

	return Observe([]string{filepath.Join(d, "setup"), filepath.Join(d, "s")}, NewCatalogs(claims, Options{Tree: root}))
}

// A branch a clock or a random number picks renders other keys on another
// run: the module's code names them, and they bind the slice too.
func TestTheKeysAModuleNamesBindTheSlice(t *testing.T) {
	files := map[string]string{
		"web/src/card.tsx": `export function Soon({ soon }) {
  const { t } = useTranslation();
  return soon < 60
    ? t("card.inMinutes", { count: soon })
    : t('card.inHours', { count: Math.round(soon / 60) });
}
const pick = Math.random() < 0.5 ? "lucky.a" : "lucky.b";
export const badge = (s) => t(` + "`status.${s}`" + `);
export const css = ` + "`p-${2}`" + `;
export const word = "title";
export const notAKey = "card.nothing";
`,
	}
	maps.Copy(files, staticCatalogs)

	root := writeTree(t, files)

	ans, err := staticObserve(t, root, "web/src/card.tsx")
	if err != nil {
		t.Fatal(err)
	}

	for _, id := range []string{
		"locale:web/locales#*/home:card.inMinutes",
		"locale:web/locales#*/home:card.inHours",
		"locale:web/locales#*/home:lucky.a",
		"locale:web/locales#*/home:lucky.b",
		"locale:web/locales#*/home:status",
		"locale:web/locales#*/home:title",
		"locale:web/locales#*/host:title",
	} {
		if !slices.Contains(ans.Touched, id) {
			t.Errorf("no %s in %v", id, ans.Touched)
		}
	}

	for _, id := range []string{
		"locale:web/locales#*/home:card.nothing",
		"locale:web/locales#*/home:",
		"locale:web/locales#*/host:",
	} {
		if slices.Contains(ans.Touched, id) {
			t.Errorf("%s in %v: a text no lookup takes and no catalog has, or a template no lookup takes", id, ans.Touched)
		}
	}
}

// A key the code passes to a lookup binds before any catalog has it, so the
// catalog adding it selects the slice; a key built from nothing fixed binds
// the whole namespace.
func TestALookupsKeyBindsBeforeACatalogHasIt(t *testing.T) {
	files := map[string]string{
		"web/src/new.tsx": `t("intro.new"); <Trans i18nKey="intro.other" />; t(` + "`${doc}.sections`" + `); t("host:tabs.names.basics");`,
	}
	maps.Copy(files, staticCatalogs)

	ans, err := staticObserve(t, writeTree(t, files), "web/src/new.tsx")
	if err != nil {
		t.Fatal(err)
	}

	for _, id := range []string{
		"locale:web/locales#*/home:intro.new",
		"locale:web/locales#*/host:intro.new",
		"locale:web/locales#*/home:intro.other",
		"locale:web/locales#*/home:",
		"locale:web/locales#*/host:",
		"locale:web/locales#*/host:tabs.names.basics",
	} {
		if !slices.Contains(ans.Touched, id) {
			t.Errorf("no %s in %v", id, ans.Touched)
		}
	}

	if slices.Contains(ans.Touched, "locale:web/locales#*/home:tabs.names.basics") {
		t.Error("a key with its namespace bound in another namespace")
	}
}

func TestAModuleTheTreeLacksCantTell(t *testing.T) {
	root := writeTree(t, staticCatalogs)

	for _, module := range []string{"web/src/gone.tsx", "../outside.tsx"} {
		if _, err := staticObserve(t, root, module); !errors.Is(err, ErrCantTell) {
			t.Errorf("%s: %v, want can't tell", module, err)
		}
	}
}

// Lookups bind the key in every language when asked to.
func TestAnyLanguageNamesTheKeyInEveryLanguage(t *testing.T) {
	d := t.TempDir()
	part(t, filepath.Join(d, "s"), "locale-keys.browser-1-1.jsonl", browserHead,
		`{"c":"web/locales","load":true}`,
		`{"c":"web/locales","l":"de","n":"home","k":"title"}`,
		`{"c":"web/locales","l":"de","n":"home","has":true}`, end)

	ans, err := Observe([]string{filepath.Join(d, "setup"), filepath.Join(d, "s")}, NewCatalogs(claimed, Options{AnyLanguage: true}))
	if err != nil {
		t.Fatal(err)
	}

	want := []string{"locale:web/locales", "locale:web/locales#*", "locale:web/locales#*/home:title", "locale:web/locales#de/home"}
	if !slices.Equal(ans.Touched, want) {
		t.Errorf("touched %v, want %v", ans.Touched, want)
	}
}

// A browser or vitest recording from before keys were named without their
// forms can't be read as one after.
func TestAnOlderBrowserRecordingCantTell(t *testing.T) {
	d := t.TempDir()
	part(t, filepath.Join(d, "s"), "locale-keys.browser-1-1.jsonl", `{"recorder":"locale-keys","version":1,"runtime":"browser"}`,
		`{"c":"web/locales","load":true}`, end)

	if _, err := observe(t, filepath.Join(d, "setup"), filepath.Join(d, "s")); !errors.Is(err, ErrCantTell) {
		t.Errorf("%v, want can't tell", err)
	}
}

// Only a recording that names lookups in every language holds the anchor
// locale-sbom gives a catalog with units: any-only; one per language never
// does, so its slices keep the catalog's files whole.
func TestOnlyAnyLanguageRecordingsHoldTheEveryLanguageAnchor(t *testing.T) {
	for _, every := range []bool{false, true} {
		d := t.TempDir()
		part(t, filepath.Join(d, "s"), "locale-keys.browser-1-1.jsonl", browserHead,
			`{"c":"web/locales","load":true}`, `{"c":"web/locales","l":"de","n":"home","k":"title"}`, end)

		ans, err := Observe([]string{filepath.Join(d, "setup"), filepath.Join(d, "s")}, NewCatalogs(claimed, Options{AnyLanguage: every}))
		if err != nil {
			t.Fatal(err)
		}

		if got := slices.Contains(ans.Touched, "locale:web/locales#*"); got != every {
			t.Errorf("languages any %v: the anchor in every language held %v", every, got)
		}
	}
}

// The anchor in every language counts like the catalog's own: a setup that
// shows it covers the slice.
func TestTheEveryLanguageAnchorIsNoSetupLikeUnit(t *testing.T) {
	d := t.TempDir()
	part(t, filepath.Join(d, "setup"), "locale-keys.browser-1-1.jsonl", browserHead, `{"c":"web/locales","load":true}`, end)
	part(t, filepath.Join(d, "s"), "locale-keys.browser-1-2.jsonl", browserHead, end)

	ans, err := Observe([]string{filepath.Join(d, "setup"), filepath.Join(d, "s")}, NewCatalogs(claimed, Options{AnyLanguage: true}))
	if err != nil {
		t.Fatal(err)
	}

	if slices.Contains(ans.SetupLike, "locale:web/locales#*") || !slices.Contains(ans.Touched, "locale:web/locales#*") {
		t.Errorf("touched %v, setup-like %v", ans.Touched, ans.SetupLike)
	}
}
