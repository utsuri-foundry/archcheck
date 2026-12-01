package main

import (
	"fmt"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// policy is architecture.json, schema 1. Field names match case-insensitively,
// as encoding/json does; unknown fields and duplicate keys are refused.
type policy struct {
	Schema                                                              int
	Status, SourceBudgetEnforcement                                     string
	SourceRoots, SourceExtensions, LanguageProfiles, IgnoredDirectories []string
	Layers                                                              []layer
	SourceBudgets                                                       map[string]budget
	Classification                                                      classification
	ForbiddenModuleNames, RequiredDocuments                             []string
}

type layer struct {
	Name, PackagePrefix, Responsibility, Verification string
	AllowedImports                                    []string
}

type budget struct{ Warning, Maximum int }

type classification struct {
	TestPathPrefixes, TestFileSuffixes, FacadeFiles, FacadeDirectories []string
}

// Budget enforcement modes: advisory only prints a note above the warning,
// enforced also fails above the maximum unless a source-length exception
// raises the ceiling for that exact file.
const (
	advisory = "advisory"
	enforced = "enforced"
)

func readPolicy(root string) (policy, error) {
	var p policy
	if err := regularPath(root, "architecture.json"); err != nil {
		return p, fmt.Errorf("architecture policy: %w", err)
	}
	data, err := os.ReadFile(filepath.Join(root, "architecture.json"))
	if err != nil {
		return p, err
	}
	if err := strictObject(data, &p); err != nil {
		return p, fmt.Errorf("read architecture policy: %w", err)
	}
	return p, p.validate(root)
}

func (p policy) validate(root string) error {
	if p.Schema != 1 || p.Status != "active" || len(p.SourceRoots) == 0 || len(p.Layers) == 0 {
		return fmt.Errorf("architecture policy must use schema 1 and be active with source roots and layers")
	}
	if p.SourceBudgetEnforcement != advisory && p.SourceBudgetEnforcement != enforced {
		return fmt.Errorf("sourceBudgetEnforcement must be %q or %q, got %q", advisory, enforced, p.SourceBudgetEnforcement)
	}
	if !slices.Equal(p.SourceExtensions, []string{"go"}) {
		return fmt.Errorf(`sourceExtensions must be ["go"]: archcheck checks Go sources only`)
	}
	for _, class := range []string{"production", "facade", "test"} {
		b := p.SourceBudgets[class]
		if b.Warning <= 0 || b.Maximum < b.Warning {
			return fmt.Errorf("invalid %s source budgets", class)
		}
	}
	if len(p.RequiredDocuments) == 0 || len(p.LanguageProfiles) == 0 || len(p.ForbiddenModuleNames) == 0 {
		return fmt.Errorf("required documents, language profiles and forbidden names must be declared")
	}
	for _, path := range append(append([]string{}, p.RequiredDocuments...), p.LanguageProfiles...) {
		if err := regularPath(root, path); err != nil {
			return fmt.Errorf("required document %s: %w", path, err)
		}
	}
	return nil
}

// check runs the source rules alone, without the repository's documents or
// exceptions; the fixture tests use it.
func check(root string, p policy) error { return inspect(root, p, io.Discard, nil) }

func inspect(root string, p policy, output io.Writer, exceptions []*exception) error {
	return filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			if path != root && slices.Contains(p.IgnoredDirectories, entry.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if !entry.Type().IsRegular() {
			return fmt.Errorf("%s: source must be a regular file; source symlinks are unsupported", rel)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if err := p.checkLength(rel, data, output, exceptions); err != nil {
			return err
		}
		// Tests and fixtures are measured above but own no package: build tags
		// and testdata directories do not hide production code from the rules.
		if strings.HasSuffix(rel, "_test.go") || slices.Contains(strings.Split(rel, "/"), "testdata") {
			return nil
		}
		return p.checkPackage(rel, path, data, exceptions)
	})
}

func (p policy) checkLength(rel string, data []byte, output io.Writer, exceptions []*exception) error {
	class := p.classify(rel)
	lines := strings.Count(string(data), "\n")
	if len(data) > 0 && data[len(data)-1] != '\n' {
		lines++
	}
	b := p.SourceBudgets[class]
	if lines > b.Warning {
		if _, err := fmt.Fprintf(output, "%s: %s %s source length %d (warning %d, maximum %d); review cohesion\n", rel, p.SourceBudgetEnforcement, class, lines, b.Warning, b.Maximum); err != nil {
			return err
		}
	}
	if p.SourceBudgetEnforcement != enforced || lines <= b.Maximum {
		return nil
	}
	dir := filepath.ToSlash(filepath.Dir(rel))
	allowed := false
	for _, e := range exceptions {
		if e.Rule != "source-length" || e.Path != rel {
			continue
		}
		ceiling, _ := strconv.Atoi(e.Value)
		for _, owner := range p.Layers {
			if within(dir, owner.PackagePrefix) && owner.Name == e.Owner && ceiling > b.Maximum && lines <= ceiling {
				e.used = true
				allowed = true
			}
		}
	}
	if !allowed {
		return fmt.Errorf("%s: %s source length %d exceeds maximum %d", rel, class, lines, b.Maximum)
	}
	return nil
}

func (p policy) checkPackage(rel, path string, data []byte, exceptions []*exception) error {
	pkg := filepath.ToSlash(filepath.Dir(rel))
	inRoot := false
	for _, prefix := range p.SourceRoots {
		inRoot = inRoot || within(pkg, prefix)
	}
	var owners []layer
	for _, candidate := range p.Layers {
		if within(pkg, candidate.PackagePrefix) {
			owners = append(owners, candidate)
		}
	}
	if !inRoot || len(owners) == 0 {
		return fmt.Errorf("%s: unowned production package %s", rel, pkg)
	}
	if len(owners) != 1 {
		return fmt.Errorf("%s: multiple owners for package %s", rel, pkg)
	}
	file, err := parser.ParseFile(token.NewFileSet(), path, data, parser.ImportsOnly)
	if err != nil {
		return err
	}
	for _, name := range append(strings.Split(pkg, "/"), file.Name.Name) {
		if slices.Contains(p.ForbiddenModuleNames, strings.ToLower(name)) {
			return fmt.Errorf("%s: forbidden production module name %q", rel, name)
		}
	}
	for _, spec := range file.Imports {
		importPath, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			return fmt.Errorf("%s: invalid import: %w", rel, err)
		}
		if slices.Contains(owners[0].AllowedImports, importPath) {
			continue
		}
		allowed := false
		for _, e := range exceptions {
			if e.Rule == "prohibited-import" && e.Path == rel && e.Value == importPath && e.Owner == owners[0].Name {
				e.used = true
				allowed = true
			}
		}
		if !allowed {
			return fmt.Errorf("%s: prohibited import %q in %s", rel, importPath, owners[0].Name)
		}
	}
	return nil
}

// within matches whole path components, so cmd/app does not own cmd/app-other.
func within(path, prefix string) bool { return path == prefix || strings.HasPrefix(path, prefix+"/") }

// classify names the budget a file is measured against. Tests take precedence
// over facades.
func (p policy) classify(path string) string {
	if strings.HasSuffix(path, "_test.go") || slices.Contains(strings.Split(path, "/"), "testdata") {
		return "test"
	}
	for _, prefix := range p.Classification.TestPathPrefixes {
		if within(path, prefix) {
			return "test"
		}
	}
	for _, suffix := range p.Classification.TestFileSuffixes {
		if strings.HasSuffix(path, suffix) {
			return "test"
		}
	}
	if slices.Contains(p.Classification.FacadeFiles, path) {
		return "facade"
	}
	for _, prefix := range p.Classification.FacadeDirectories {
		if within(path, prefix) {
			return "facade"
		}
	}
	return "production"
}

// regularPath accepts an exact repository file: never a glob, a directory, a
// path outside the root or a symbolic link anywhere along the way.
func regularPath(root, path string) error {
	if !fs.ValidPath(path) || path == "." || strings.ContainsAny(path, `\*?[]`) {
		return fmt.Errorf("invalid exact repository path %q", path)
	}
	current := root
	for _, part := range strings.Split(path, "/") {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if err != nil {
			return err
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return fmt.Errorf("symlink is unsupported: %s", path)
		}
	}
	info, err := os.Stat(current)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("not a regular file: %s", path)
	}
	return nil
}
