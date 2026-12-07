package graph

import (
	"maps"
	"slices"
	"strings"
	"testing"
)

// clockTests are two packages that hand a context to a dependency, which calls its methods, and to
// a func value it holds; one's tests make a context of a type of their own: only its test binary
// holds one.
var clockTests = map[string]string{
	"press/vendor/example.com/tpl/wait.go": `package tpl

import "context"

func Wait(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }
`,
	"press/wallet/wallet.go": `package wallet

import (
	"context"

	"example.com/tpl"
)

func Pay(ctx context.Context) int { return len(tpl.Wait(ctx).Error()) }
`,
	"press/wallet/helpers_test.go": `package wallet

import (
	"context"
	"time"
)

type endsAfter struct {
	context.Context
	at time.Time
}

func (e endsAfter) Deadline() (deadline time.Time, ok bool) { return e.at, true }

func soon() context.Context { return endsAfter{Context: context.Background(), at: time.Now()} }
`,
	"press/wallet/hook_test.go": `package wallet

import (
	"testing"

	"example.com/tpl"
)

func TestHook(t *testing.T) { tpl.Hook(endsAfter{}) }
`,
	"press/wallet/soon_test.go": `package wallet

import "testing"

func TestSoon(t *testing.T) { _ = Pay(soon()) }
`,
	"press/wallet/pay_test.go": `package wallet

import (
	"context"
	"testing"
)

func TestPay(t *testing.T) { _ = Pay(endsAfter{Context: context.Background()}) }
`,
	"press/wallet/other_test.go": `package wallet

import (
	"context"
	"testing"
)

func TestOther(t *testing.T) { _ = Pay(context.Background()) }
`,
	"press/api/api.go": `package api

import (
	"context"

	"example.com/tpl"
)

func Check(ctx context.Context) bool { tpl.Hook(ctx); return tpl.Wait(ctx) == nil }
`,
	"press/api/api_test.go": `package api

import (
	"context"
	"testing"
)

func TestCheck(t *testing.T) { _ = Check(context.Background()) }
`,
}

func clockSlices() []Slice {
	slice := func(name, src string, list ...string) Slice {
		return Slice{Suite: "backend", Name: name, HasList: true, Sources: []string{src}, List: list}
	}

	return []Slice{
		slice("pay", "press/wallet/pay_test.go", "go:press/wallet#func:Pay"),
		slice("other", "press/wallet/other_test.go", "go:press/wallet#func:Pay"),
		slice("soon", "press/wallet/soon_test.go", "go:press/wallet#func:Pay"),
		slice("hook", "press/wallet/hook_test.go"),
		slice("api", "press/api/api_test.go", "go:press/api#func:Check"),
	}
}

func TestATestTypeBindsOnlyTheTestsOfItsOwnBinary(t *testing.T) {
	on := atLevel2()
	off := maps.Clone(on)
	delete(off, NarrowInterfaceMethods)

	changed := maps.Clone(clockTests)
	changed["press/wallet/helpers_test.go"] = strings.Replace(clockTests["press/wallet/helpers_test.go"], "at time.Time", "at, from time.Time", 1)

	for name, narrowings := range map[string]map[string]bool{"on": on, "off": off} {
		t.Run("interface-methods "+name, func(t *testing.T) {
			base, head := pressRoot(t, clockTests), pressRoot(t, changed)

			// the tests that make one, by name or through a helper, select; another package's
			// binary never holds one
			if got := bothWays(t, base, head, narrowings, clockSlices()); !slices.Equal(got, []string{"hook", "pay", "soon"}) {
				t.Errorf("selects %v, want [hook pay soon]", got)
			}
		})
	}
}
