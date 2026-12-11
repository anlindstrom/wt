// Command archdocs writes the import tables of docs/architecture.md from what
// `go list` says the packages import.
//
// A region is a pair of comment lines in the document:
//
//	<!-- imports:begin commands -->
//	<!-- imports:end -->
//
// "commands" is each package under internal/commands with the command
// packages it imports; "domain" is each other package under internal/ with
// the packages of this module it imports. Packages that exist for tests and
// the tools under internal/tools are left out. Everything between the two
// lines is replaced; the prose around a region is written by hand.
//
//	go run ./internal/tools/archdocs [-doc docs/architecture.md] [-check]
//
// -check writes nothing and fails when the document would change.
// `make arch-docs` runs it, and `make lint` checks it.
package main

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
)

func main() {
	docPath := flag.String("doc", "docs/architecture.md", "the document whose regions are rewritten")
	check := flag.Bool("check", false, "write nothing; exit 1 when the document is out of date with the imports")
	flag.Parse()
	if err := run(*docPath, *check); err != nil {
		fmt.Fprintln(os.Stderr, "archdocs:", err)
		os.Exit(1)
	}
}

func run(docPath string, check bool) error {
	imports, err := listImports()
	if err != nil {
		return err
	}
	doc, err := os.ReadFile(docPath)
	if err != nil {
		return err
	}
	out, err := rewrite(string(doc), imports)
	if err != nil {
		return fmt.Errorf("%s: %w", docPath, err)
	}
	if out == string(doc) {
		return nil
	}
	if check {
		return fmt.Errorf("%s is out of date with the packages' imports: run make arch-docs and commit it", docPath)
	}
	return os.WriteFile(docPath, []byte(out), 0o644) //nolint:gosec // G703: docPath is the -doc flag of a build tool a developer runs on their own checkout
}

// listImports is, for each package under internal/, the packages of this
// module it imports, both without the module's path. GOOS is fixed so the
// answer does not turn on the machine that asks.
func listImports() (map[string][]string, error) {
	cmd := exec.Command("go", "list", "-f", `{{.Module.Path}} {{.ImportPath}} {{join .Imports " "}}`, "./internal/...")
	cmd.Env = append(os.Environ(), "GOOS=linux", "GOFLAGS=")
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go list: %w", err)
	}
	imports := map[string][]string{}
	for line := range strings.Lines(string(out)) {
		f := strings.Fields(line)
		module := f[0] + "/"
		own := []string{}
		for _, imp := range f[2:] {
			if rest, ok := strings.CutPrefix(imp, module); ok {
				own = append(own, rest)
			}
		}
		imports[strings.TrimPrefix(f[1], module)] = own
	}
	return imports, nil
}

const commands = "internal/commands"

// forTests is a package that exists for tests, or a build tool.
func forTests(pkg string) bool {
	return strings.HasSuffix(pkg, "test") || strings.HasSuffix(pkg, "testkit") || strings.HasPrefix(pkg, "internal/tools/")
}

func isCommand(pkg string) bool { return pkg == commands || strings.HasPrefix(pkg, commands+"/") }

// short is a package as the document names it: `kit`, `wtsync`, `schema`,
// and `commands` for the root command package.
func short(pkg string) string {
	pkg = strings.TrimPrefix(pkg, commands+"/")
	return "`" + strings.TrimPrefix(pkg, "internal/") + "`"
}

// table is the region's rows: each package keep takes, with those of its
// imports that edge takes, and after the table the packages with none.
func table(imports map[string][]string, heading string, keep, edge func(pkg string) bool) string {
	var rows, none []string
	for _, pkg := range slices.Sorted(func(yield func(string) bool) {
		for pkg := range imports {
			if !forTests(pkg) && keep(pkg) && !yield(pkg) {
				return
			}
		}
	}) {
		var to []string
		for _, imp := range imports[pkg] {
			if edge(imp) {
				to = append(to, short(imp))
			}
		}
		if len(to) == 0 {
			none = append(none, short(pkg))
			continue
		}
		rows = append(rows, "| "+short(pkg)+" | "+strings.Join(to, ", ")+" |")
	}
	out := "| Package | " + heading + " |\n|---|---|\n" + strings.Join(rows, "\n") + "\n"
	if len(none) > 0 {
		out += "\nNone: " + strings.Join(none, ", ") + ".\n"
	}
	return out
}

var region = regexp.MustCompile(`(?s)(<!-- imports:begin (\S+) -->\n).*?(<!-- imports:end -->)`)

func rewrite(doc string, imports map[string][]string) (string, error) {
	var bad []string
	found := 0
	out := region.ReplaceAllStringFunc(doc, func(m string) string {
		found++
		parts := region.FindStringSubmatch(m)
		var body string
		switch parts[2] {
		case "commands":
			body = table(imports, "Imports, of the command packages", isCommand, isCommand)
		case "domain":
			body = table(imports, "Imports, of this module", func(p string) bool { return !isCommand(p) }, func(string) bool { return true })
		default:
			bad = append(bad, parts[2])
			return m
		}
		return parts[1] + body + parts[3]
	})
	switch {
	case len(bad) > 0:
		return "", fmt.Errorf("unknown imports region: %s", strings.Join(bad, ", "))
	case found != 2:
		return "", fmt.Errorf("want the two imports regions, commands and domain, found %d", found)
	}
	return out, nil
}
