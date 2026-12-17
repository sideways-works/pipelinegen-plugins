package main

import (
	"bufio"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/sideways-works/pipelinegen/plugin"

	"github.com/sideways-works/pipelinegen-plugins/sbom/locale/catalog"
)

var Version = "dev"

const roleCatalog = "catalog"

// inlineUnits is the most units an answer carries on stdout; a larger one
// goes into sets.jsonl.
const inlineUnits = 2000

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	return plugin.Serve(args, stdin, stdout, stderr, map[string]plugin.Handler{
		plugin.CallDescribe: func([]byte) (any, error) { return describe(), nil },
		plugin.CallDetect:   detect,
		plugin.CallUnits:    func(in []byte) (any, error) { return units(in, stderr) },
	})
}

func describe() plugin.Description {
	return plugin.Description{
		Protocol:     plugin.Protocol,
		Kind:         plugin.KindSBOM,
		Name:         "locale-sbom",
		Version:      Version,
		Namespaces:   []string{catalog.Namespace},
		Capabilities: []string{plugin.CallDetect, plugin.CallUnits},
		Narrowings: []plugin.Narrowing{{
			Name:  catalog.Narrowing,
			OffAt: 3,
			Note: "a slice that depends on a catalog file depends on the keys it was seen to look up, in each language, " +
				"misses included; it misses text a test takes from the file other than through a recorded lookup",
		}},
		Candidates: catalog.Candidates,
		Inputs:     map[string]string{plugin.CallDetect: plugin.PerFile, plugin.CallUnits: plugin.PerSet},
	}
}

// anchor is the unit a recording must hold for the core to take the keys
// it looked up for a catalog's files. With units: any-only the keys in one
// language are no units, so only a recorder that names lookups in every
// language may stand for the files: it alone adds the catalog's anchor in
// every language. A recorder naming lookups per language would name units
// that don't exist and bind nothing; without that anchor its slices keep
// the files whole.
func anchor(cat string, anyOnly bool) string {
	if anyOnly {
		return catalog.AnyAnchorID(cat)
	}

	return catalog.ID(cat)
}

// detect claims every catalog file. A claim's anchor is the catalog's own
// unit, which a recorder adds whenever it ran for that catalog, so the core
// may replace a slice's path to the file by the keys the slice looked up.
func detect(in []byte) (any, error) {
	var req plugin.DetectRequest
	if err := json.Unmarshal(in, &req); err != nil {
		return nil, fmt.Errorf("reading the request: %w", err)
	}

	anyOnly, err := unitsConfig(req.Config)
	if err != nil {
		return nil, err
	}

	claims := []plugin.Claim{}

	for _, p := range req.Paths {
		ok, err := catalog.Claimable(req.Tree, p)
		if err != nil {
			return nil, err
		}

		if ok {
			f, _ := catalog.Locate(p)
			claims = append(claims, plugin.Claim{
				Path: p, Role: roleCatalog, ByUnits: catalog.Narrowing, Anchor: anchor(f.Catalog, anyOnly),
			})
		}
	}

	return plugin.DetectAnswer{Claims: claims}, nil
}

func units(in []byte, stderr io.Writer) (any, error) {
	var req plugin.TreeRequest
	if err := json.Unmarshal(in, &req); err != nil {
		return nil, fmt.Errorf("reading the request: %w", err)
	}

	anyOnly, err := unitsConfig(req.Config)
	if err != nil {
		return nil, err
	}

	c := claimedFiles(req.Claimed)

	asked := req.Paths
	if len(asked) == 0 {
		asked = slices.Sorted(maps.Keys(c.files))
	}

	var (
		a    answering
		cats = map[string]bool{}
		nss  = map[nsKey]bool{}
		gone []string
	)

	for _, p := range asked {
		f, claimed := c.files[p]
		if !claimed {
			gone = append(gone, p)

			if lf, ok := catalog.Locate(p); ok {
				cats[lf.Catalog] = true
				nss[nsKey{lf.Catalog, lf.NS}] = true
			}

			continue
		}

		cats[f.Catalog] = true
		nss[nsKey{f.Catalog, f.NS}] = true

		if err := a.add(fileSet(req.Tree, f, anyOnly)); err != nil {
			return nil, err
		}
	}

	for _, k := range slices.SortedFunc(maps.Keys(nss), nsKey.compare) {
		// a namespace no language has any more holds no unit; the gone set
		// below answers its paths
		if len(c.byNS[k]) == 0 {
			continue
		}

		if err := a.add(nsSet(req.Tree, k, c.byNS[k])); err != nil {
			return nil, err
		}
	}

	if len(a.cantFor) > 0 {
		return nil, cantTell(stderr, a.cantFor)
	}

	for _, cat := range slices.Sorted(maps.Keys(cats)) {
		a.sets = append(a.sets, catalogSet(cat, c.byCat[cat], anyOnly))
	}

	if len(gone) > 0 {
		slices.Sort(gone)
		a.sets = append(a.sets, plugin.Set{Group: gone[0], Inputs: []string{}, Absent: gone, Units: []plugin.Unit{}})
	}

	slices.SortFunc(a.sets, func(x, y plugin.Set) int { return strings.Compare(x.Group, y.Group) })

	return answer(req.Work, mergeSameInputs(a.sets))
}

type claimed struct {
	files map[string]catalog.File
	byCat map[string][]catalog.File
	byNS  map[nsKey][]catalog.File
}

func claimedFiles(claims []plugin.Claim) claimed {
	c := claimed{files: map[string]catalog.File{}, byCat: map[string][]catalog.File{}, byNS: map[nsKey][]catalog.File{}}

	for _, cl := range claims {
		f, ok := catalog.Locate(cl.Path)
		if cl.Role != roleCatalog || !ok {
			continue
		}

		c.files[cl.Path] = f
		c.byCat[f.Catalog] = append(c.byCat[f.Catalog], f)
		k := nsKey{f.Catalog, f.NS}
		c.byNS[k] = append(c.byNS[k], f)
	}

	return c
}

// answering gathers the sets of an answer and the files it couldn't read.
type answering struct {
	sets    []plugin.Set
	cantFor []string
}

func (a *answering) add(s plugin.Set, err error) error {
	if errors.Is(err, errUnreadable) {
		a.cantFor = append(a.cantFor, err.Error())

		return nil
	}

	if err != nil {
		return err
	}

	a.sets = append(a.sets, s)

	return nil
}

var errUnreadable = errors.New("can't read the catalog")

var errConfig = errors.New("config")

// unitsAny is the config's `units` for a correlator that names every
// lookup in every language (locale-correlator's `languages: any`): the keys
// in one language are left out, as no recording names them.
const unitsAny = "any-only"

func unitsConfig(c map[string]any) (bool, error) {
	v, ok := c["units"]
	if !ok {
		return false, nil
	}

	if s, ok := v.(string); ok && s == unitsAny {
		return true, nil
	}

	return false, fmt.Errorf("%w: units is %v; it is %q or left out", errConfig, v, unitsAny)
}

func cantTell(stderr io.Writer, whys []string) error {
	for _, why := range whys {
		if _, err := fmt.Fprintln(stderr, "locale-sbom: "+why); err != nil {
			break
		}
	}

	return fmt.Errorf("%w: %s", plugin.ErrCantTell, strings.Join(whys, "; "))
}

// fileSet holds a file's units: its namespace being there and, unless
// anyOnly, each key of it in its language.
func fileSet(tree string, f catalog.File, anyOnly bool) (plugin.Set, error) {
	nodes, err := parseFile(tree, f)
	if err != nil {
		return plugin.Set{}, err
	}

	if anyOnly {
		nodes = nil
	}

	s := plugin.Set{Group: f.Path, Inputs: []string{f.Path}}
	s.Units = append(s.Units, plugin.Unit{
		ID: catalog.NSID(f.Catalog, f.Lang, f.NS), Group: catalog.Group(f.Catalog, f.Lang, f.NS, ""),
		Digest: catalog.PresentDigest(), File: f.Path, Kind: catalog.KindNamespace, Executable: true,
		Label: f.Lang + "/" + f.NS + " is there",
	})

	for _, n := range nodes {
		// a key's id reads as its label; only the whole namespace gets one
		kind, label := catalog.KindKey, ""
		if !n.Leaf {
			kind = catalog.KindObject
		}

		if n.Key == "" {
			label = f.Lang + "/" + f.NS + ", whole"
		}

		s.Units = append(s.Units, plugin.Unit{
			ID: catalog.KeyID(f.Catalog, f.Lang, f.NS, n.Key), Group: catalog.Group(f.Catalog, f.Lang, f.NS, n.Key),
			Digest: n.Digest, File: f.Path, Kind: kind, Executable: true, Label: label,
		})
	}

	return s, nil
}

type nsKey struct{ cat, ns string }

func (k nsKey) compare(o nsKey) int {
	return cmp.Or(strings.Compare(k.cat, o.cat), strings.Compare(k.ns, o.ns))
}

func parseFile(tree string, f catalog.File) ([]catalog.Node, error) {
	b, err := os.ReadFile(filepath.Join(tree, filepath.FromSlash(f.Path))) //nolint:gosec // a claimed file of the tree
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", f.Path, err)
	}

	top, err := catalog.Parse(b)
	if err != nil {
		return nil, fmt.Errorf("%w %s: %w", errUnreadable, f.Path, err)
	}

	return catalog.Families(catalog.Nodes(top)), nil
}

// nsSet holds a namespace's keys in every language at once. Its inputs are
// the namespace's file in each language, so a change to any of them, or a
// language's file added or removed, asks again.
func nsSet(tree string, k nsKey, files []catalog.File) (plugin.Set, error) {
	group := catalog.Group(k.cat, catalog.AnyLang, k.ns, "")
	s := plugin.Set{Group: group, Inputs: []string{}, Units: []plugin.Unit{}}

	type seen struct {
		lines []string
		leaf  bool
	}

	keys := map[string]*seen{}

	for _, f := range files {
		s.Inputs = append(s.Inputs, f.Path)

		nodes, err := parseFile(tree, f)
		if err != nil {
			return plugin.Set{}, err
		}

		for _, n := range nodes {
			e, ok := keys[n.Key]
			if !ok {
				e = &seen{leaf: true}
				keys[n.Key] = e
			}

			e.lines = append(e.lines, f.Lang+"\t"+n.Digest)
			e.leaf = e.leaf && n.Leaf
		}
	}

	slices.Sort(s.Inputs)

	for _, key := range slices.Sorted(maps.Keys(keys)) {
		e := keys[key]
		slices.Sort(e.lines)

		kind, label := catalog.KindKey, ""
		if !e.leaf {
			kind = catalog.KindObject
		}

		if key == "" {
			label = catalog.AnyLang + "/" + k.ns + ", whole"
		}

		s.Units = append(s.Units, plugin.Unit{
			ID: catalog.AnyKeyID(k.cat, k.ns, key), Group: catalog.Group(k.cat, catalog.AnyLang, k.ns, key),
			Digest: catalog.Digest([]byte(strings.Join(e.lines, "\n"))), Kind: kind, Executable: true, Label: label,
		})
	}

	return s, nil
}

// catalogSet's inputs are every file of the catalog, so a file added or gone
// asks again.
func catalogSet(cat string, files []catalog.File, anyOnly bool) plugin.Set {
	s := plugin.Set{Group: cat, Inputs: []string{}, Units: []plugin.Unit{}}

	langs := map[string]bool{}

	for _, f := range files {
		s.Inputs = append(s.Inputs, f.Path)
		langs[f.Lang] = true
	}

	slices.Sort(s.Inputs)

	if len(files) == 0 {
		return s
	}

	s.Units = append(s.Units, plugin.Unit{
		ID: catalog.ID(cat), Group: cat, Digest: catalog.PresentDigest(),
		Kind: catalog.KindCatalog, Executable: true, Label: "the catalog " + cat,
	})

	if anyOnly {
		s.Units = append(s.Units, plugin.Unit{
			ID: catalog.AnyAnchorID(cat), Group: cat, Digest: catalog.PresentDigest(),
			Kind: catalog.KindCatalog, Executable: true, Label: "the catalog " + cat + " in every language",
		})
	}

	for _, l := range slices.Sorted(maps.Keys(langs)) {
		s.Units = append(s.Units, plugin.Unit{
			ID: catalog.LangID(cat, l), Group: cat, Digest: catalog.PresentDigest(),
			Kind: catalog.KindLanguage, Executable: true, Label: l + " is there",
		})
	}

	return s
}

// mergeSameInputs makes one set of the sets that read the same files (a
// namespace in one language only, a catalog of one file per language and
// its namespace in every language): the core keys a set by its inputs, so
// two such sets would take one place in its cache.
func mergeSameInputs(sets []plugin.Set) []plugin.Set {
	out := make([]plugin.Set, 0, len(sets))
	at := map[string]int{}

	for _, s := range sets {
		key := strings.Join(s.Inputs, "\x00") + "\x01" + strings.Join(s.Absent, "\x00")

		i, ok := at[key]
		if !ok {
			at[key] = len(out)
			out = append(out, s)

			continue
		}

		out[i].Units = append(out[i].Units, s.Units...)
	}

	return out
}

func answer(work string, sets []plugin.Set) (any, error) {
	n := 0
	for _, s := range sets {
		n += len(s.Units)
	}

	if n <= inlineUnits || work == "" {
		return plugin.UnitsAnswer{Sets: sets}, nil
	}

	f, err := os.Create(filepath.Join(work, "sets.jsonl")) //nolint:gosec // the call's own work directory
	if err != nil {
		return nil, fmt.Errorf("writing the answer: %w", err)
	}

	w := bufio.NewWriter(f)
	enc := json.NewEncoder(w)

	for _, s := range sets {
		if err := enc.Encode(s); err != nil {
			_ = f.Close() //nolint:errcheck // the write already failed

			return nil, fmt.Errorf("writing the answer: %w", err)
		}
	}

	if err := errors.Join(w.Flush(), f.Close()); err != nil {
		return nil, fmt.Errorf("writing the answer: %w", err)
	}

	return plugin.UnitsAnswer{Files: []string{"sets.jsonl"}}, nil
}
