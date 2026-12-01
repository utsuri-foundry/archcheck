package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestCommand(t *testing.T) {
	good, _ := policyFixture(t)
	bad, _ := policyFixture(t)
	writeFile(t, bad, "src/code.go", "package source\nimport _ \"net/http\"\n")
	for _, tc := range []struct {
		name         string
		args         []string
		code         int
		stdout, errs string
	}{
		{"clean repository", []string{"-C", good}, 0, "", ""},
		{"violation", []string{"-C", bad}, 1, "", `archcheck: src/code.go: prohibited import "net/http" in source`},
		{"version", []string{"-version"}, 0, "archcheck ", ""},
		{"unknown flag", []string{"-x"}, 2, "", "flag provided but not defined"},
		{"stray argument", []string{"-C", good, "extra"}, 2, "", `unexpected argument "extra"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := command(tc.args, &stdout, &stderr); code != tc.code {
				t.Fatalf("exit %d, want %d (stderr %q)", code, tc.code, stderr.String())
			}
			if !strings.Contains(stdout.String(), tc.stdout) || !strings.Contains(stderr.String(), tc.errs) {
				t.Fatalf("stdout %q, stderr %q; want %q and %q", stdout.String(), stderr.String(), tc.stdout, tc.errs)
			}
		})
	}
}
