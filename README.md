# archcheck

`archcheck` keeps a Go repository's structure the way the repository says it
is. The repository declares its architecture in `architecture.json`; the check
fails when the code drifts from it:

- every production package has exactly one owning layer;
- each layer imports only the packages it lists, standard library included;
- generic catch-all names (`util`, `common`, `helpers`, ...) are refused for
  production packages and directories;
- the documents the policy requires exist;
- source files stay within their length budgets, as notes or as hard limits;
- every exception is exact, owned, dated, unexpired, actually used, and linked
  to the record that will remove it.

It reads only the policy files and Go sources, needs nothing but the Go
toolchain, and has no dependencies outside the standard library.

## Use

Go 1.24 or later, as a tool of the module:

```sh
go get -tool github.com/utsuri-foundry/archcheck@latest
go tool archcheck            # from the repository root
go tool archcheck -C path    # or point it at the root
go tool archcheck -version
```

A Makefile target is the usual way in:

```make
architecture:
	go tool archcheck
```

Exit status: 0 when the repository follows its policy, 1 with the first
violation on standard error, 2 for a usage error. Notes about long files go to
standard output and never change the exit status on their own.

## architecture.json

Schema 1. Field names match case-insensitively; duplicate keys (case
included), unknown fields and trailing data are refused, so an alias cannot
quietly replace a rule.

| Field | Meaning |
| --- | --- |
| `schema` | `1`. |
| `status` | `"active"`. |
| `sourceExtensions` | `["go"]`. |
| `sourceRoots` | Directories production packages may live under, for example `["cmd", "internal"]`. A package outside them is unowned. |
| `ignoredDirectories` | Directory names skipped wherever they appear (`.git`, `vendor`, build output). |
| `layers` | The owners. Each has `name`, `packagePrefix` (owns that directory and everything below it, by whole path components: `cmd/app` does not own `cmd/app-other`), `allowedImports` (the exact import paths it may use, standard library included), and free-text `responsibility` and `verification`. Exactly one layer must own each production package. |
| `forbiddenModuleNames` | Names refused for any production directory or package name, compared in lower case. |
| `requiredDocuments` | Exact repository files that must exist (no globs, directories or symbolic links). |
| `languageProfiles` | Optional. Exact repository files, checked like `requiredDocuments`: language guides kept in the repository. A repository that follows shared standards by reference declares its profiles where it records that reference, and leaves this empty or out. |
| `sourceBudgetEnforcement` | `"advisory"` or `"enforced"`, see below. |
| `sourceBudgets` | `{"production": {...}, "facade": {...}, "test": {...}}`, each `{"warning": n, "maximum": m}` with `0 < n <= m`, in lines. |
| `classification` | Which files count as tests or facades for the budgets: `testPathPrefixes`, `testFileSuffixes`, `facadeFiles`, `facadeDirectories`. Files ending in `_test.go` and files under any `testdata` directory are always tests. Anything else is production. |

Tests and fixtures (`_test.go`, `testdata/`) are measured against the test
budget but own no package and are not checked for imports. Build tags do not
hide a file: every `.go` file is read.

### Source budgets

A file longer than its class's `warning` gets a note asking for a cohesion
review. With `"advisory"` that is all, whatever its length. With
`"enforced"`, a file longer than its class's `maximum` fails, unless a
`source-length` exception gives that exact file a higher ceiling.

## architecture-exceptions.json

Required, even when empty: `{"schema": 1, "exceptions": []}`. Each exception:

| Field | Meaning |
| --- | --- |
| `rule` | `"prohibited-import"` or `"source-length"`. |
| `path` | The exact `.go` file it applies to. |
| `value` | For `prohibited-import`, the exact import path; for `source-length`, the file's ceiling in lines, above the class maximum (only with enforced budgets). |
| `owner` | The layer that owns `path`; an exception owned by another layer does not apply. |
| `reason` | Why the rule is waived for now. |
| `created`, `expires` | Dates, `YYYY-MM-DD`. The exception is valid from `created` through `expires` inclusive; an expired or future-dated exception fails the check. |
| `removalTask` | The record of the work that will remove the exception (below). |

An exception that nothing uses fails the check too, so a fixed file cannot
leave its waiver behind. Two exceptions for the same rule, path and value are
refused.

### Removal records

`removalTask` is either:

- **a Markdown file in the repository** (a path ending in `.md`). Its first
  line is a heading naming the file, `# <name without .md>`, and it has
  exactly one `Status:` line whose value is `open`, `planned` or `blocked`
  (case-insensitive). A record marked done fails the check while its
  exception remains. For example `docs/debt/remove-http-import.md`:

  ```markdown
  # remove-http-import

  Status: open

  The import of net/http in internal/store/fetch.go moves to internal/client.
  ```

- **a reference archcheck cannot read**, such as an issue URL or a task code
  (`https://github.com/org/repo/issues/12`, `PRJ-123`): one token, no spaces.
  The exception's `expires` date is then what holds the removal to account.

## Versions

Releases are tags, `vX.Y.Z`. A change to either file format, or a new rule that
can fail a repository that passed before, is a new major version; new optional
behaviour is a minor version; fixes are patches.

## Development

```sh
gofmt -l .
go vet ./...
go test -race ./...
```

## License

Apache License 2.0, see `LICENSE`.
