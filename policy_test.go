package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var testNow = time.Date(2026, 10, 23, 12, 0, 0, 0, time.UTC)

func policyFixture(t *testing.T) (string, policy) {
	t.Helper()
	root := t.TempDir()
	p := policy{Schema: 1, Status: "active", SourceBudgetEnforcement: advisory, SourceExtensions: []string{"go"}, SourceRoots: []string{"src"}, IgnoredDirectories: []string{".git"}, LanguageProfiles: []string{"go.md"}, RequiredDocuments: []string{"README.md"}, ForbiddenModuleNames: []string{"utils", "common"}, Layers: []layer{{Name: "source", PackagePrefix: "src", AllowedImports: []string{"fmt"}}}, SourceBudgets: map[string]budget{"production": {3, 5}, "facade": {2, 4}, "test": {5, 7}}, Classification: classification{TestPathPrefixes: []string{"src/fixtures"}, TestFileSuffixes: []string{"_spec.go"}, FacadeFiles: []string{"src/main.go"}, FacadeDirectories: []string{"src/entry"}}}
	writeFile(t, root, "README.md", "# Fixture\n")
	writeFile(t, root, "go.md", "# Go\n")
	writeFile(t, root, "src/code.go", "package source\nimport \"fmt\"\nvar _ = fmt.Println\n")
	writeJSON(t, root, "architecture.json", p)
	writeFile(t, root, "architecture-exceptions.json", `{"schema":1,"exceptions":[]}`)
	return root, p
}

func enforcedFixture(t *testing.T) (string, policy) {
	t.Helper()
	root, p := policyFixture(t)
	p.SourceBudgetEnforcement = enforced
	writeJSON(t, root, "architecture.json", p)
	return root, p
}

func writeFile(t *testing.T, root, path, body string) {
	t.Helper()
	full := filepath.Join(root, path)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeJSON(t *testing.T, root, path string, value any) {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, root, path, string(data))
}

func checkError(t *testing.T, err error, want string) {
	t.Helper()
	if want == "" {
		if err != nil {
			t.Fatal(err)
		}
		return
	}
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("got %v; want %q", err, want)
	}
}

func TestPolicyChecks(t *testing.T) {
	cases := []struct {
		name   string
		change func(*testing.T, string, *policy)
		want   string
	}{
		{"valid", func(t *testing.T, r string, p *policy) {}, ""},
		{"missing document", func(t *testing.T, r string, p *policy) {
			p.RequiredDocuments = append(p.RequiredDocuments, "missing.md")
		}, "required document missing.md"},
		{"missing language profile", func(t *testing.T, r string, p *policy) { p.LanguageProfiles = []string{"absent.md"} }, "required document absent.md"},
		{"no language profiles", func(t *testing.T, r string, p *policy) { p.LanguageProfiles = nil }, ""},
		{"no required documents", func(t *testing.T, r string, p *policy) { p.RequiredDocuments = nil }, "required documents and forbidden names"},
		{"directory document", func(t *testing.T, r string, p *policy) { p.RequiredDocuments = []string{"src"} }, "not a regular file"},
		{"traversal document", func(t *testing.T, r string, p *policy) { p.RequiredDocuments = []string{"../README.md"} }, "invalid exact"},
		{"symlink document", func(t *testing.T, r string, p *policy) {
			if err := os.Symlink("README.md", filepath.Join(r, "link.md")); err != nil {
				t.Fatal(err)
			}
			p.RequiredDocuments = []string{"link.md"}
		}, "symlink"},
		{"generic package", func(t *testing.T, r string, p *policy) { writeFile(t, r, "src/code.go", "package utils\n") }, "forbidden production module name"},
		{"generic directory", func(t *testing.T, r string, p *policy) {
			writeFile(t, r, "src/common/deep/code.go", "package source\n")
		}, "forbidden production module name"},
		{"component matching", func(t *testing.T, r string, p *policy) {
			writeFile(t, r, "src/commonplace/code.go", "package source\n")
		}, ""},
		{"test generic name excluded", func(t *testing.T, r string, p *policy) { writeFile(t, r, "src/example_test.go", "package utils\n") }, ""},
		{"multiple owners", func(t *testing.T, r string, p *policy) { p.Layers = append(p.Layers, p.Layers[0]) }, "multiple owners"},
		{"source symlink", func(t *testing.T, r string, p *policy) {
			if err := os.Symlink("code.go", filepath.Join(r, "link.go")); err != nil {
				t.Fatal(err)
			}
		}, "source symlinks"},
		{"invalid budgets", func(t *testing.T, r string, p *policy) { p.SourceBudgets["test"] = budget{5, 4} }, "invalid test source budgets"},
		{"unknown enforcement", func(t *testing.T, r string, p *policy) { p.SourceBudgetEnforcement = "strict" }, "sourceBudgetEnforcement must be"},
		{"enforced is accepted", func(t *testing.T, r string, p *policy) { p.SourceBudgetEnforcement = enforced }, ""},
		{"other languages", func(t *testing.T, r string, p *policy) { p.SourceExtensions = []string{"go", "rs"} }, "Go sources only"},
		{"inactive", func(t *testing.T, r string, p *policy) { p.Status = "draft" }, "schema 1 and be active"},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			r, p := policyFixture(t)
			tt.change(t, r, &p)
			writeJSON(t, r, "architecture.json", p)
			checkError(t, runAt(r, testNow, io.Discard), tt.want)
		})
	}
}

func TestPolicyJSON(t *testing.T) {
	for name, body := range map[string]string{
		"duplicate key":   `{"schema":1,"schema":1}`,
		"case alias":      `{"schema":1,"Schema":1}`,
		"unknown field":   `{"schema":1,"layerz":[]}`,
		"trailing object": `{"schema":1} {}`,
		"not an object":   `[1]`,
	} {
		t.Run(name, func(t *testing.T) {
			r, _ := policyFixture(t)
			writeFile(t, r, "architecture.json", body)
			checkError(t, runAt(r, testNow, io.Discard), "read architecture policy")
		})
	}
	r, _ := policyFixture(t)
	if err := os.Remove(filepath.Join(r, "architecture.json")); err != nil {
		t.Fatal(err)
	}
	checkError(t, runAt(r, testNow, io.Discard), "architecture policy")
}

func TestClassification(t *testing.T) {
	_, p := policyFixture(t)
	// Tests take precedence over facade directories; prefixes match components.
	cases := map[string]string{"src/code.go": "production", "src/main.go": "facade", "src/entry/parse.go": "facade", "src/entry/parse_test.go": "test", "src/entrypoint/code.go": "production", "src/fixtures/example.go": "test", "src/fixtures-other/code.go": "production", "src/check_spec.go": "test", "src/testdata/tagged.go": "test"}
	for path, want := range cases {
		if got := p.classify(path); got != want {
			t.Errorf("%s: %s, want %s", path, got, want)
		}
	}
}

func TestAdvisoryBudgets(t *testing.T) {
	r, _ := policyFixture(t)
	writeFile(t, r, "src/main.go", "package main\n\n// third line without trailing newline")
	writeFile(t, r, "src/example_test.go", "package source\n"+strings.Repeat("\n", 8))
	writeFile(t, r, "src/testdata/example.go", "//go:build ignored\n\npackage example\n"+strings.Repeat("\n", 7))
	writeFile(t, r, "src/large.go", "package source\n"+strings.Repeat("\n", 7))
	var out bytes.Buffer
	// Advisory: above the maximum is a note, never a failure.
	checkError(t, runAt(r, testNow, &out), "")
	for _, want := range []string{"src/main.go: advisory facade source length 3", "src/example_test.go: advisory test source length 9", "src/testdata/example.go: advisory test source length 10", "src/large.go: advisory production source length 8"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in %s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "src/code.go:") {
		t.Fatal("warning at threshold instead of above it")
	}
}

func TestEnforcedBudgets(t *testing.T) {
	for _, tc := range []struct {
		path, class string
		ceiling     int
	}{
		{"src/large.go", "production", 5},
		{"src/main.go", "facade", 4},
		{"src/example_test.go", "test", 7},
		{"src/testdata/example.go", "test", 7},
	} {
		t.Run(tc.path, func(t *testing.T) {
			r, _ := enforcedFixture(t)
			writeFile(t, r, tc.path, "package source\n"+strings.Repeat("\n", tc.ceiling-1))
			var out bytes.Buffer
			checkError(t, runAt(r, testNow, &out), "")
			if !strings.Contains(out.String(), "enforced "+tc.class+" source length") {
				t.Fatalf("missing cohesion note in %q", out.String())
			}
			writeFile(t, r, tc.path, "package source\n"+strings.Repeat("\n", tc.ceiling))
			checkError(t, runAt(r, testNow, io.Discard), "exceeds maximum")
		})
	}
}

func TestOwnershipAndImports(t *testing.T) {
	for _, tc := range []struct{ path, body, want string }{
		{"outside/file.go", "package other\n", "unowned production"},
		{"src-other/file.go", "package other\n", "unowned production"},
		{"src/tagged.go", "//go:build alternate\n\npackage source\nimport _ \"net/http\"\n", "prohibited import"},
		{"src/ignored/.git/file.go", "package other\nimport _ \"net/http\"\n", ""},
	} {
		t.Run(tc.path, func(t *testing.T) {
			r, _ := policyFixture(t)
			writeFile(t, r, tc.path, tc.body)
			checkError(t, runAt(r, testNow, io.Discard), tc.want)
		})
	}
}

// The fixtures under testdata/ carry their own policy (testdata/policy.json).
func TestFixtures(t *testing.T) {
	data, err := os.ReadFile("testdata/policy.json")
	if err != nil {
		t.Fatal(err)
	}
	var p policy
	if err := strictObject(data, &p); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct{ name, want string }{
		{"allowed", ""},
		{"unowned", "unowned production package internal/unowned"},
		{"prohibited", `prohibited import "net/http" in app-command`},
		{"tagged", `prohibited import "net/http" in app-command`},
		{"outside-root", "unowned production package unexpected"},
		{"prefix-collision", "unowned production package cmd/app-other"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			checkError(t, check(filepath.Join("testdata", tt.name), p), tt.want)
		})
	}
}
