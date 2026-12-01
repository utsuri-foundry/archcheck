package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// exception is one entry of architecture-exceptions.json, schema 1. Two rules
// exist: prohibited-import (Value is the exact import path) and source-length
// (Value is the file's ceiling in lines, above the class maximum, and needs
// enforced budgets). Every exception must be exact, owned by the layer that
// owns its file, dated, unexpired, used, and linked to the record of its
// removal.
type exception struct {
	Rule        string `json:"rule"`
	Path        string `json:"path"`
	Value       string `json:"value"`
	Owner       string `json:"owner"`
	Reason      string `json:"reason"`
	Created     string `json:"created"`
	Expires     string `json:"expires"`
	RemovalTask string `json:"removalTask"`
	used        bool
}

func (e *exception) UnmarshalJSON(data []byte) error {
	type fields exception
	return strictObject(data, (*fields)(e))
}

// strictObject decodes a JSON object into target, refusing duplicate keys
// (case-insensitive, so an alias cannot silently replace a constraint),
// unknown fields and trailing data.
func strictObject(data []byte, target any) error {
	d := json.NewDecoder(bytes.NewReader(data))
	opening, err := d.Token()
	if err != nil || opening != json.Delim('{') {
		return fmt.Errorf("expected JSON object")
	}
	seen := map[string]bool{}
	for d.More() {
		token, err := d.Token()
		if err != nil {
			return err
		}
		key, ok := token.(string)
		if !ok || seen[strings.ToLower(key)] {
			return fmt.Errorf("duplicate or invalid JSON field %v", token)
		}
		seen[strings.ToLower(key)] = true
		var value json.RawMessage
		if err := d.Decode(&value); err != nil {
			return err
		}
	}
	if _, err := d.Token(); err != nil {
		return err
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return fmt.Errorf("trailing JSON")
	}
	d = json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	return d.Decode(target)
}

func readExceptions(root string, now time.Time, p policy) ([]*exception, error) {
	const filename = "architecture-exceptions.json"
	if err := regularPath(root, filename); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(filepath.Join(root, filename))
	if err != nil {
		return nil, err
	}
	var registry struct {
		Schema     int
		Exceptions []*exception
	}
	if err := strictObject(data, &registry); err != nil {
		return nil, fmt.Errorf("exception registry: %w", err)
	}
	if registry.Schema != 1 || registry.Exceptions == nil {
		return nil, fmt.Errorf("exception registry requires schema 1 and an exceptions array")
	}
	today := now.UTC().Format(time.DateOnly)
	seen := map[string]bool{}
	for _, e := range registry.Exceptions {
		if e == nil {
			return nil, fmt.Errorf("null exception")
		}
		if (e.Rule != "prohibited-import" && e.Rule != "source-length") || e.Value == "" || strings.ContainsAny(e.Value, "*?[]\\ \t\n\r") || strings.TrimSpace(e.Owner) == "" || strings.TrimSpace(e.Reason) == "" {
			return nil, fmt.Errorf("malformed exception for %s: exact rule, value, owner and reason required", e.Path)
		}
		if e.Rule == "source-length" {
			if p.SourceBudgetEnforcement != enforced {
				return nil, fmt.Errorf("source-length exception for %s: budgets are %s, so there is no maximum to raise", e.Path, p.SourceBudgetEnforcement)
			}
			if ceiling, err := strconv.Atoi(e.Value); err != nil || ceiling <= 0 {
				return nil, fmt.Errorf("malformed exception for %s: a source-length value is a positive number of lines", e.Path)
			}
		}
		if !strings.HasSuffix(e.Path, ".go") {
			return nil, fmt.Errorf("exception must target an exact Go file: %s", e.Path)
		}
		if err := regularPath(root, e.Path); err != nil {
			return nil, fmt.Errorf("exception target: %w", err)
		}
		for _, date := range []string{e.Created, e.Expires} {
			if _, err := time.Parse(time.DateOnly, date); err != nil {
				return nil, fmt.Errorf("invalid exception date %q", date)
			}
		}
		if e.Created > today || e.Expires < e.Created || e.Expires < today {
			return nil, fmt.Errorf("exception is future-dated, expired or has reversed dates: %s", e.Path)
		}
		key := e.Rule + "\x00" + e.Path + "\x00" + e.Value
		if seen[key] {
			return nil, fmt.Errorf("duplicate exception: %s %q", e.Path, e.Value)
		}
		seen[key] = true
		if err := removalRecord(root, e.RemovalTask); err != nil {
			return nil, fmt.Errorf("exception removal task: %w", err)
		}
	}
	return registry.Exceptions, nil
}

// removalRecord checks what an exception's removalTask names. A repository
// Markdown file (a path ending in .md) is read: its first line is a heading
// naming the file (# <name without .md>) and it carries exactly one
// "Status:" line in an open state. Anything else is a reference to a record
// archcheck cannot read (an issue URL, a task code): it must be one token,
// and the exception's expiry date is then what holds the removal to account.
func removalRecord(root, ref string) error {
	if strings.TrimSpace(ref) == "" || strings.ContainsAny(ref, " \t\n\r") {
		return fmt.Errorf("a removal record is required: a repository .md path, an issue URL or a task code, without spaces; got %q", ref)
	}
	if !strings.HasSuffix(ref, ".md") || strings.Contains(ref, "://") {
		return nil
	}
	if err := regularPath(root, ref); err != nil {
		return err
	}
	data, err := os.ReadFile(filepath.Join(root, ref))
	if err != nil {
		return err
	}
	name := strings.TrimSuffix(filepath.Base(ref), ".md")
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	if strings.TrimSpace(lines[0]) != "# "+name {
		return fmt.Errorf("removal record must start with a heading naming it (# %s): %s", name, ref)
	}
	status := ""
	for _, line := range lines[1:] {
		value, ok := strings.CutPrefix(strings.TrimSpace(line), "Status:")
		if !ok {
			continue
		}
		if status != "" {
			return fmt.Errorf("removal record has more than one Status line: %s", ref)
		}
		status = strings.ToLower(strings.TrimSpace(value))
	}
	switch status {
	case "open", "planned", "blocked":
		return nil
	case "":
		return fmt.Errorf("removal record has no Status line: %s", ref)
	default:
		return fmt.Errorf("removal record must be open, planned or blocked (a nonterminal state), not %q: %s", status, ref)
	}
}
