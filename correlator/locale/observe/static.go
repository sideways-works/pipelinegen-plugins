package observe

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/sideways-works/pipelinegen-plugins/sbom/locale/catalog"
)

// keyIndex is every key (with every base its forms name) of each namespace
// of each catalog, in any language.
type keyIndex map[string]map[string]map[string]bool

func (c *Catalogs) index() (keyIndex, error) {
	if c.keys != nil {
		return c.keys, nil
	}

	idx := keyIndex{}

	for _, f := range c.files {
		b, err := os.ReadFile(filepath.Join(c.tree, filepath.FromSlash(f.Path)))
		if err != nil {
			return nil, fmt.Errorf("%w: reading %s: %w", ErrCantTell, f.Path, err)
		}

		top, err := catalog.Parse(b)
		if err != nil {
			return nil, fmt.Errorf("%w: %s: %w", ErrCantTell, f.Path, err)
		}

		if idx[f.Catalog] == nil {
			idx[f.Catalog] = map[string]map[string]bool{}
		}

		ns := idx[f.Catalog][f.NS]
		if ns == nil {
			ns = map[string]bool{}
			idx[f.Catalog][f.NS] = ns
		}

		for _, n := range catalog.Families(catalog.Nodes(top)) {
			ns[n.Key] = true
		}
	}

	c.keys = idx

	return idx, nil
}

var (
	// A quoted text shaped like a key, or a template's text up to its
	// first substitution.
	quoted   = []*regexp.Regexp{regexp.MustCompile(`"([A-Za-z0-9_.:\-]+)"`), regexp.MustCompile(`'([A-Za-z0-9_.:\-]+)'`)}
	template = regexp.MustCompile("`([A-Za-z0-9_.:\\-]*)(`|\\$\\{)")
	// What comes right before a key a lookup takes: t( and i18n.t(,
	// exists(, i18nKey= and i18nKey={.
	lookupBefore = regexp.MustCompile(`(?:\bt|\bexists|\bi18nKey\s*=\s*\{?)\s*\(?\s*$`)
)

// staticKeys are the units of the keys a module's code names: every text
// shaped like a key of a catalog's namespace, and for a key built at run
// time from a fixed start (`status.${s}`) the object the start names. Text
// shaped like no key binds only where a lookup takes it: a key the code
// names before a catalog has it.
func (c *Catalogs) staticKeys(module string, cats map[string]bool, ids map[string]bool) error {
	if !catalog.InTree(module) {
		return fmt.Errorf("%w: a recording names the module %q, which is outside the tree", ErrCantTell, module)
	}

	b, err := os.ReadFile(filepath.Join(c.tree, filepath.FromSlash(module)))
	if err != nil {
		return fmt.Errorf("%w: a recording names the module %s, which the tree lacks: %w", ErrCantTell, module, err)
	}

	idx, err := c.index()
	if err != nil {
		return err
	}

	text := string(b)

	for _, re := range quoted {
		for _, m := range re.FindAllStringSubmatchIndex(text, -1) {
			lit := text[m[2]:m[3]]
			inLookup := before(text, m[0])

			if strings.HasSuffix(lit, ".") {
				bindStart(idx, cats, lit, inLookup, ids)
			} else {
				bindKey(idx, cats, lit, inLookup, ids)
			}
		}
	}

	for _, m := range template.FindAllStringSubmatchIndex(text, -1) {
		lit := text[m[2]:m[3]]
		inLookup := before(text, m[0])

		if text[m[4]:m[5]] == "`" {
			bindKey(idx, cats, lit, inLookup, ids)
		} else {
			bindStart(idx, cats, lit, inLookup, ids)
		}
	}

	return nil
}

// split takes an i18next namespace prefix (ns:key) off a key when the
// catalog has that namespace.
func split(nss map[string]map[string]bool, lit string) (ns, key string, ok bool) {
	ns, key, found := strings.Cut(lit, ":")
	if !found {
		return "", lit, false
	}

	_, ok = nss[ns]

	return ns, key, ok
}

func bindKey(idx keyIndex, cats map[string]bool, lit string, inLookup bool, ids map[string]bool) {
	if lit == "" {
		return
	}

	for cat := range cats {
		nss := idx[cat]

		ns, key, named := split(nss, lit)
		for n, keys := range nss {
			if named && n != ns {
				continue
			}

			if keys[key] || inLookup {
				ids[catalog.AnyKeyID(cat, n, key)] = true
			}
		}
	}
}

// bindStart binds the object a key's fixed start names (card. for
// card.${x}, card for card.in${x}), or a namespace whole when a lookup
// takes a key without a fixed object.
func bindStart(idx keyIndex, cats map[string]bool, start string, inLookup bool, ids map[string]bool) {
	for cat := range cats {
		nss := idx[cat]

		ns, rest, named := split(nss, start)

		parent, _, dotted := strings.CutLast(rest, ".")

		for n, keys := range nss {
			if named && n != ns {
				continue
			}

			switch {
			case dotted && (keys[parent] || inLookup):
				ids[catalog.AnyKeyID(cat, n, parent)] = true
			case !dotted && inLookup:
				ids[catalog.AnyKeyID(cat, n, "")] = true
			}
		}
	}
}

// before tells whether a lookup takes the text starting at i; it reads a
// few characters back, a cut word at the window's start counting as a
// whole one, which can only bind more.
func before(text string, i int) bool {
	return lookupBefore.MatchString(text[max(0, i-24):i])
}
