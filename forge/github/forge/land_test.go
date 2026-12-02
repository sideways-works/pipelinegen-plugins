package forge

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/sideways-works/pipelinegen/plugin"
)

func TestAChangeTellsTheTitleAndAuthorATrainLandsItWith(t *testing.T) {
	f := pullsHost(t, `[{"number": 7, "title": "feat: a coupon", "user": {"login": "ana", "id": 101},
		"created_at": "2026-01-01T00:00:00Z", "head": {"sha": "`+headSHA+`", "ref": "b", "repo": {"id": 1}}, "base": {"ref": "main", "repo": {"id": 1}}}]`)

	got := listChanges(t, f, plugin.ChangesArgs{Base: "main"})
	if len(got) != 1 || got[0].Title != "feat: a coupon" || got[0].Author == nil || *got[0].Author != (plugin.Person{Name: "ana", Email: "101+ana@users.noreply.github.com"}) {
		t.Fatalf("the change: %+v", got)
	}
}

func TestClosingAChangeCommentsThenClosesIt(t *testing.T) {
	f := &fakeGitHub{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.seen = append(f.seen, sent{Method: r.Method, Path: r.URL.Path})
		f.mu.Unlock()

		write(w, `{}`)
	}))
	t.Cleanup(f.Close)

	drive(t, f, plugin.CallClose, plugin.CloseArgs{Change: "pr-7", Comment: "Landed on main as abc by train 1."})

	want := []sent{{Method: "POST", Path: "/repos/o/r/issues/7/comments"}, {Method: "PATCH", Path: "/repos/o/r/pulls/7"}}
	if len(f.seen) != len(want) || f.seen[0].Method != want[0].Method || f.seen[0].Path != want[0].Path || f.seen[1].Method != want[1].Method || f.seen[1].Path != want[1].Path {
		t.Errorf("requests: %+v", f.seen)
	}

	if _, err := Round(plugin.CallClose, plugin.ExchangeRequest{Args: []byte(`{"change": "7", "comment": "x"}`), Config: map[string]any{"remote": "https://github.com/o/r.git"}}, nil); err == nil {
		t.Error("a change that is no pull request")
	}
}
