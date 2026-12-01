package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func exceptionFixture(t *testing.T) (string, exception) {
	t.Helper()
	root, _ := policyFixture(t)
	writeFile(t, root, "src/code.go", "package source\nimport _ \"net/http\"\n")
	record := "docs/debt/remove-import.md"
	writeFile(t, root, record, "# remove-import\n\nStatus: open\n\nRemove the net/http import.\n")
	return root, exception{Rule: "prohibited-import", Path: "src/code.go", Value: "net/http", Owner: "source", Reason: "Temporary boundary migration", Created: "2026-10-22", Expires: "2026-10-24", RemovalTask: record}
}

func saveExceptions(t *testing.T, root string, entries ...exception) {
	t.Helper()
	writeJSON(t, root, "architecture-exceptions.json", struct {
		Schema     int         `json:"schema"`
		Exceptions []exception `json:"exceptions"`
	}{1, entries})
}

func TestExceptionLifecycle(t *testing.T) {
	cases := []struct {
		name   string
		change func(*testing.T, string, *exception)
		want   string
	}{
		{"valid exact exception", func(t *testing.T, r string, e *exception) {}, ""},
		{"inclusive expiry date", func(t *testing.T, r string, e *exception) { e.Expires = "2026-10-23" }, ""},
		{"expired", func(t *testing.T, r string, e *exception) { e.Expires = "2026-10-22" }, "expired"},
		{"impossible date", func(t *testing.T, r string, e *exception) { e.Created = "2026-02-30" }, "invalid exception date"},
		{"future date", func(t *testing.T, r string, e *exception) { e.Created = "2026-10-24" }, "future-dated"},
		{"reversed dates", func(t *testing.T, r string, e *exception) { e.Expires = "2026-10-21" }, "reversed dates"},
		{"missing owner", func(t *testing.T, r string, e *exception) { e.Owner = " " }, "malformed exception"},
		{"wrong owner", func(t *testing.T, r string, e *exception) { e.Owner = "other" }, "prohibited import"},
		{"missing reason", func(t *testing.T, r string, e *exception) { e.Reason = "" }, "malformed exception"},
		{"unknown rule", func(t *testing.T, r string, e *exception) { e.Rule = "anything" }, "malformed exception"},
		{"wildcard import", func(t *testing.T, r string, e *exception) { e.Value = "net/*" }, "malformed exception"},
		{"wildcard path", func(t *testing.T, r string, e *exception) { e.Path = "src/*.go" }, "invalid exact"},
		{"traversal", func(t *testing.T, r string, e *exception) { e.Path = "../src/code.go" }, "invalid exact"},
		{"directory target", func(t *testing.T, r string, e *exception) { e.Path = "src" }, "exact Go file"},
		{"missing target", func(t *testing.T, r string, e *exception) { e.Path = "src/missing.go" }, "exception target"},
		{"unused", func(t *testing.T, r string, e *exception) { writeFile(t, r, "src/code.go", "package source\n") }, "unused exception"},
		{"import now permitted", func(t *testing.T, r string, e *exception) {
			e.Value = "fmt"
			writeFile(t, r, "src/code.go", "package source\nimport _ \"fmt\"\n")
		}, "unused exception"},
		{"no broad coverage", func(t *testing.T, r string, e *exception) {
			writeFile(t, r, "src/other.go", "package source\nimport _ \"net/http\"\n")
		}, "src/other.go: prohibited import"},
		{"another import", func(t *testing.T, r string, e *exception) {
			writeFile(t, r, "src/code.go", "package source\nimport (_ \"net/http\";_ \"os\")\n")
		}, "prohibited import \"os\""},
		{"missing record", func(t *testing.T, r string, e *exception) { e.RemovalTask = "docs/debt/absent.md" }, "exception removal task"},
		{"record anywhere in the repository", func(t *testing.T, r string, e *exception) {
			writeFile(t, r, "notes/remove-import.md", "# remove-import\nStatus: planned\n")
			e.RemovalTask = "notes/remove-import.md"
		}, ""},
		{"record outside the repository", func(t *testing.T, r string, e *exception) { e.RemovalTask = "../remove-import.md" }, "invalid exact"},
		{"symlink record", func(t *testing.T, r string, e *exception) {
			if err := os.Symlink("remove-import.md", filepath.Join(r, "docs/debt/linked.md")); err != nil {
				t.Fatal(err)
			}
			e.RemovalTask = "docs/debt/linked.md"
		}, "symlink"},
		{"issue URL", func(t *testing.T, r string, e *exception) { e.RemovalTask = "https://example.com/issues/12" }, ""},
		{"task code", func(t *testing.T, r string, e *exception) { e.RemovalTask = "PRJ-123" }, ""},
		{"no record", func(t *testing.T, r string, e *exception) { e.RemovalTask = "" }, "a removal record is required"},
		{"prose instead of a record", func(t *testing.T, r string, e *exception) { e.RemovalTask = "remove it later" }, "a removal record is required"},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			r, e := exceptionFixture(t)
			tt.change(t, r, &e)
			saveExceptions(t, r, e)
			checkError(t, runAt(r, testNow, io.Discard), tt.want)
		})
	}
}

func TestSourceLengthException(t *testing.T) {
	for _, tc := range []struct {
		name, ceiling, owner, expiry, want string
		lines                              int
	}{
		{"at finite ceiling", "8", "source", "2026-10-24", "", 8},
		{"beyond ceiling", "8", "source", "2026-10-24", "exceeds maximum", 9},
		{"wrong owner", "8", "other", "2026-10-24", "exceeds maximum", 8},
		{"unused", "8", "source", "2026-10-24", "unused exception", 3},
		{"expired", "8", "source", "2026-10-22", "expired", 8},
		{"no unlimited ceiling", "0", "source", "2026-10-24", "positive number of lines", 8},
		{"not a number", "many", "source", "2026-10-24", "positive number of lines", 8},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, e := exceptionFixture(t)
			_, p := enforcedFixture(t)
			writeJSON(t, r, "architecture.json", p)
			e.Rule, e.Value, e.Owner, e.Expires = "source-length", tc.ceiling, tc.owner, tc.expiry
			writeFile(t, r, e.Path, "package source\n"+strings.Repeat("\n", tc.lines-1))
			saveExceptions(t, r, e)
			checkError(t, runAt(r, testNow, io.Discard), tc.want)
		})
	}
	t.Run("advisory budgets have no maximum to raise", func(t *testing.T) {
		r, e := exceptionFixture(t)
		e.Rule, e.Value = "source-length", "8"
		writeFile(t, r, e.Path, "package source\n"+strings.Repeat("\n", 7))
		saveExceptions(t, r, e)
		checkError(t, runAt(r, testNow, io.Discard), "budgets are advisory")
	})
}

func TestMalformedRegistries(t *testing.T) {
	for _, body := range []string{`{}`, `{"schema":2,"exceptions":[]}`, `{"schema":1,"exceptions":null}`, `{"schema":1,"exceptions":[]} {}`, `{"schema":1,"exceptions":[null]}`, `{"schema":1,"exceptions":[],"ignore":true}`} {
		t.Run(body, func(t *testing.T) {
			r, p := policyFixture(t)
			writeFile(t, r, "architecture-exceptions.json", body)
			if _, err := readExceptions(r, testNow, p); err == nil {
				t.Fatal("accepted malformed registry")
			}
		})
	}
	r, e := exceptionFixture(t)
	saveExceptions(t, r, e, e)
	checkError(t, runAt(r, testNow, io.Discard), "duplicate exception")
	r, _ = policyFixture(t)
	if err := os.Remove(filepath.Join(r, "architecture-exceptions.json")); err != nil {
		t.Fatal(err)
	}
	checkError(t, runAt(r, testNow, io.Discard), "architecture-exceptions.json")
}

func TestAmbiguousExceptionFields(t *testing.T) {
	for _, body := range []string{
		`{"schema":1,"schema":1,"exceptions":[]}`,
		`{"schema":1,"Schema":1,"exceptions":[]}`,
		`{"schema":1,"exceptions":[{"Rule":"prohibited-import","rule":"prohibited-import"}]}`,
		`{"schema":1,"exceptions":[{"unknown":"field"}]}`,
	} {
		t.Run(body, func(t *testing.T) {
			r, p := policyFixture(t)
			writeFile(t, r, "architecture-exceptions.json", body)
			if _, err := readExceptions(r, testNow, p); err == nil {
				t.Fatal("accepted ambiguous or unknown fields")
			}
		})
	}
}

func TestRemovalRecordStates(t *testing.T) {
	for _, status := range []string{"open", "planned", "blocked", "Open", "done", "closed", "bogus"} {
		t.Run(status, func(t *testing.T) {
			r, e := exceptionFixture(t)
			writeFile(t, r, e.RemovalTask, "# remove-import\n\nStatus: "+status+"\n")
			err := removalRecord(r, e.RemovalTask)
			switch strings.ToLower(status) {
			case "open", "planned", "blocked":
				checkError(t, err, "")
			default:
				checkError(t, err, "nonterminal")
			}
		})
	}
	for name, body := range map[string]string{
		"wrong heading":    "# other\n\nStatus: open\n",
		"missing status":   "# remove-import\n\nNo status here.\n",
		"duplicate status": "# remove-import\n\nStatus: done\nStatus: open\n",
		"empty file":       "",
	} {
		t.Run(name, func(t *testing.T) {
			r, e := exceptionFixture(t)
			writeFile(t, r, e.RemovalTask, body)
			if err := removalRecord(r, e.RemovalTask); err == nil {
				t.Fatal("accepted an invalid or ambiguous removal record")
			}
		})
	}
}
