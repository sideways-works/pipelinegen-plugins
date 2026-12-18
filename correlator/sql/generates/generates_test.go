package generates

import (
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/sideways-works/pipelinegen-plugins/sbom/go/decls"
	"github.com/sideways-works/pipelinegen/plugin"
)

const tree = "testdata/tree"

func claimed(t *testing.T) []plugin.Claim {
	t.Helper()

	var paths []string

	err := filepath.WalkDir(tree, func(p string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}

		paths = append(paths, filepath.ToSlash(strings.TrimPrefix(p, tree+string(filepath.Separator))))

		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	return Claims(paths)
}

func links(t *testing.T, searchPath ...string) []string {
	t.Helper()

	sets, err := Sets(tree, claimed(t), nil, searchPath)
	if err != nil {
		t.Fatal(err)
	}

	var out []string

	for _, s := range sets {
		for _, ln := range s.Links {
			if ln.Kind != plugin.LinkGenerates || ln.Narrowing != Narrowing || ln.While != plugin.WhileOn {
				t.Errorf("link %+v", ln)
			}

			out = append(out, ln.From+" > "+ln.To)
		}
	}

	slices.Sort(out)

	return out
}

func TestClaimsLeaveOutTestsAndIgnoredDirs(t *testing.T) {
	var got []string
	for _, c := range claimed(t) {
		got = append(got, c.Path)
	}

	want := []string{"broken/a.go", "broken/b.go", "seed/ok.go", "seed/seed.go", "store/built.go", "store/other_os.go", "store/store.go", "store/values.go"}
	if !slices.Equal(got, want) {
		t.Errorf("claims %v, want %v", got, want)
	}
}

func TestLinksFromConstantWrites(t *testing.T) {
	want := []string{
		Unread + " > go:store#method:Store.Dynamic",
		Unread + " > go:store#method:Store.Shadowed",
		Unread + " > go:store#method:Store.Translate",
		"pg:data:app.notes > go:store#method:Store.Rename",
		"pg:data:public.archive > go:store#method:Store.Archive",
		"pg:data:public.audit > go:store#method:Store.Load",
		"pg:data:public.events > go:store#method:Store.Load",
		"pg:data:public.hosts > go:seed#func:Run",
		"pg:data:public.notes > go:store#method:Store.AddNote",
		"pg:data:public.notes > go:store#method:Store.Archive",
		"pg:data:public.sessions > go:store#method:Store.Later",
		"pg:data:public.tags > go:store#method:Store.Tag",
		"pg:data:public.users > go:seed#func:Users",
	}

	if got := links(t); !slices.Equal(got, want) {
		t.Errorf("links\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestUnqualifiedNamesInEverySchemaOfThePath(t *testing.T) {
	got := links(t, "app", "public")
	for _, want := range []string{"pg:data:app.tags > go:store#method:Store.Tag", "pg:data:public.tags > go:store#method:Store.Tag", "pg:data:app.notes > go:store#method:Store.Rename"} {
		if !slices.Contains(got, want) {
			t.Errorf("%s missing from %v", want, got)
		}
	}

	if slices.Contains(got, "pg:data:public.notes > go:store#method:Store.Rename") {
		t.Error("a qualified name went to the search path")
	}
}

func TestEveryTargetIsAGoSBOMUnit(t *testing.T) {
	units := map[string]bool{}

	for _, dir := range []string{"store", "seed", "broken"} {
		p, err := decls.Read(tree, dir)
		if err != nil {
			t.Fatal(err)
		}

		for _, u := range p.Units {
			units[string(u.ID)] = true
		}
	}

	for _, ln := range links(t) {
		_, to, _ := strings.Cut(ln, " > ")
		if strings.HasPrefix(ln, Unread) {
			continue
		}

		if !units[to] {
			t.Errorf("%s is no unit go-sbom lists", to)
		}
	}
}

func TestPathsAnswerTheirPackageOnly(t *testing.T) {
	sets, err := Sets(tree, claimed(t), []string{"seed/ok.go", "gone/deleted.go"}, nil)
	if err != nil {
		t.Fatal(err)
	}

	if len(sets) != 2 || sets[0].Group != "gone" || len(sets[0].Inputs) != 0 || len(sets[0].Links) != 0 || sets[1].Group != "seed" ||
		!slices.Equal(sets[1].Inputs, []string{"seed/ok.go", "seed/seed.go"}) || len(sets[1].Links) != 2 {
		t.Errorf("sets %+v", sets)
	}
}

func TestFirstWord(t *testing.T) {
	for in, want := range map[string]string{
		"  insert into x":            "insert",
		"-- note\n( WITH a AS (x)":   "WITH",
		"/* a */ /* b */COPY t FROM": "COPY",
		"-- only a comment":          "",
		"":                           "",
	} {
		if got := firstWord(in); got != want {
			t.Errorf("firstWord(%q) = %q, want %q", in, got, want)
		}
	}
}
