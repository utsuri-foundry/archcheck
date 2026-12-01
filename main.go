// Command archcheck enforces a Go repository's declared architecture: the
// policy in architecture.json and the exceptions in
// architecture-exceptions.json, both described in the README.
//
// Usage:
//
//	archcheck [-C dir]
//	archcheck -version
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"runtime/debug"
	"time"
)

func main() {
	os.Exit(command(os.Args[1:], os.Stdout, os.Stderr))
}

func command(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("archcheck", flag.ContinueOnError)
	flags.SetOutput(stderr)
	dir := flags.String("C", ".", "repository root holding architecture.json")
	version := flags.Bool("version", false, "print the archcheck version and exit")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() != 0 {
		fmt.Fprintf(stderr, "archcheck: unexpected argument %q\n", flags.Arg(0))
		return 2
	}
	if *version {
		fmt.Fprintln(stdout, "archcheck", moduleVersion())
		return 0
	}
	if err := runAt(*dir, time.Now().UTC(), stdout); err != nil {
		fmt.Fprintln(stderr, "archcheck:", err)
		return 1
	}
	return 0
}

func moduleVersion() string {
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		return info.Main.Version
	}
	return "(devel)"
}

func runAt(root string, now time.Time, output io.Writer) error {
	p, err := readPolicy(root)
	if err != nil {
		return err
	}
	exceptions, err := readExceptions(root, now, p)
	if err != nil {
		return err
	}
	if err := inspect(root, p, output, exceptions); err != nil {
		return err
	}
	for _, e := range exceptions {
		if !e.used {
			return fmt.Errorf("unused exception: %s %s %q", e.Path, e.Rule, e.Value)
		}
	}
	return nil
}
