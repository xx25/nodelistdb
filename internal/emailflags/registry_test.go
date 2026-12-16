package emailflags

import (
	"sort"
	"strings"
	"testing"

	nodelist "github.com/xx25/go-nodelist"
)

// The email flags this package knows how to resolve are the email
// protocol and email address flags of the shared registry: no more, so
// that nothing is resolved the registry does not call an email flag, and
// no fewer, so that a flag added there is not silently ignored here.
func TestSpecsAreTheRegistrysEmailFlags(t *testing.T) {
	var registry, here []string
	for _, f := range nodelist.KnownFlags() {
		if f.Internet == nodelist.InternetEmailProtocol || f.Internet == nodelist.InternetEmailAddress {
			registry = append(registry, f.Name)
		}
	}
	for name := range specs {
		here = append(here, name)
	}
	sort.Strings(registry)
	sort.Strings(here)
	if got, want := strings.Join(here, " "), strings.Join(registry, " "); got != want {
		t.Errorf("email flags here: %s; in the registry: %s", got, want)
	}
	// The presentation order names each of them once.
	ordered := append([]string(nil), order...)
	sort.Strings(ordered)
	if got, want := strings.Join(ordered, " "), strings.Join(here, " "); got != want {
		t.Errorf("flags in the presentation order: %s; with a spec: %s", got, want)
	}
}
