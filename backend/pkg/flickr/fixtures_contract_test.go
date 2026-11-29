package flickr

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var methodLiteral = regexp.MustCompile(`"flickr\.([A-Za-z.]+)"`)

// TestEveryClientMethodHasAContractFixture keeps AC1 of the client honest: a
// Flickr method added to the client without a checked-in response fixture, or
// a fixture that is not a Flickr "ok" envelope, fails here instead of being
// discovered by a crawl.
func TestEveryClientMethodHasAContractFixture(t *testing.T) {
	sources, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	methods := map[string]string{}
	for _, source := range sources {
		if strings.HasSuffix(source, "_test.go") {
			continue
		}
		body, err := os.ReadFile(source)
		if err != nil {
			t.Fatal(err)
		}
		for _, match := range methodLiteral.FindAllStringSubmatch(string(body), -1) {
			if name := match[1]; name != "call" {
				methods[name] = source
			}
		}
	}
	if len(methods) < 20 {
		t.Fatalf("found %d Flickr methods in the client sources, expected the full crawler set", len(methods))
	}
	for name, source := range methods {
		body, err := os.ReadFile(filepath.Join("testdata", name+".json"))
		if err != nil {
			t.Errorf("method flickr.%s (%s) has no fixture: %v", name, source, err)
			continue
		}
		var envelope struct {
			Stat string `json:"stat"`
		}
		if err := json.Unmarshal(body, &envelope); err != nil || envelope.Stat != "ok" {
			t.Errorf("fixture %s.json is not a Flickr ok envelope (stat=%q, error=%v)", name, envelope.Stat, err)
		}
	}
}
