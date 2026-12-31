package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

func main() {
	base := flag.String("base", "", "base git revision")
	dir := flag.String("dir", ".", "repository root directory")
	flag.Parse()

	if *base == "" {
		fmt.Fprintln(os.Stderr, "errorfcheck: -base is required")
		os.Exit(2)
	}

	findings, err := checkRepo(*dir, *base)
	if err != nil {
		fmt.Fprintf(os.Stderr, "errorfcheck: %v\n", err)
		os.Exit(2)
	}
	for _, f := range findings {
		fmt.Fprintln(os.Stderr, f)
	}
	if len(findings) > 0 {
		os.Exit(1)
	}
}

func checkRepo(dir, base string) ([]string, error) {
	if _, err := runGit(dir, "rev-parse", "--verify", base+"^{commit}"); err != nil {
		return nil, fmt.Errorf("invalid base revision %q: %w", base, err)
	}

	diffOut, err := runGit(dir, "diff", "--unified=0", "--no-color", base, "--", "*.go")
	if err != nil {
		return nil, fmt.Errorf("git diff failed: %w", err)
	}
	changedLines := parseDiffLines(diffOut)

	untrackedOut, err := runGit(dir, "ls-files", "--others", "--exclude-standard", "--", "*.go")
	if err != nil {
		return nil, fmt.Errorf("git ls-files failed: %w", err)
	}

	var findings []string
	for rel, lines := range changedLines {
		path := filepath.Join(dir, filepath.FromSlash(rel))
		if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
			continue
		}
		fileFindings, err := checkFile(path, rel, lines)
		if err != nil {
			return nil, err
		}
		findings = append(findings, fileFindings...)
	}

	for _, rel := range strings.Split(strings.TrimSpace(untrackedOut), "\n") {
		if rel == "" {
			continue
		}
		if _, already := changedLines[rel]; already {
			continue
		}
		path := filepath.Join(dir, filepath.FromSlash(rel))
		fileFindings, err := checkFile(path, rel, nil)
		if err != nil {
			return nil, err
		}
		findings = append(findings, fileFindings...)
	}

	return findings, nil
}

func runGit(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return "", fmt.Errorf("%w: %s", err, msg)
		}
		return "", err
	}
	return stdout.String(), nil
}

func parseDiffLines(diff string) map[string]map[int]bool {
	result := make(map[string]map[int]bool)
	var file string
	var line int
	for _, raw := range strings.Split(diff, "\n") {
		switch {
		case strings.HasPrefix(raw, "+++ b/"):
			file = strings.TrimPrefix(raw, "+++ b/")
			if _, ok := result[file]; !ok {
				result[file] = make(map[int]bool)
			}
		case strings.HasPrefix(raw, "@@ "):
			fields := strings.Fields(raw)
			if len(fields) >= 3 && strings.HasPrefix(fields[2], "+") {
				numStr, _, _ := strings.Cut(strings.TrimPrefix(fields[2], "+"), ",")
				if n, err := strconv.Atoi(numStr); err == nil {
					line = n
				}
			}
		case strings.HasPrefix(raw, "+") && !strings.HasPrefix(raw, "+++"):
			if file != "" {
				result[file][line] = true
			}
			line++
		}
	}
	return result
}

func checkFile(path, rel string, changedLines map[int]bool) ([]string, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", rel, err)
	}

	fmtAliases := make(map[string]bool)
	for _, imp := range file.Imports {
		importPath, err := strconv.Unquote(imp.Path.Value)
		if err != nil || importPath != "fmt" {
			continue
		}
		if imp.Name != nil {
			if imp.Name.Name != "_" && imp.Name.Name != "." {
				fmtAliases[imp.Name.Name] = true
			}
		} else {
			fmtAliases["fmt"] = true
		}
	}
	if len(fmtAliases) == 0 {
		return nil, nil
	}

	var findings []string
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) < 2 {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "Errorf" {
			return true
		}
		ident, ok := sel.X.(*ast.Ident)
		if !ok || !fmtAliases[ident.Name] {
			return true
		}
		lit, ok := call.Args[0].(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			return true
		}
		format, err := strconv.Unquote(lit.Value)
		if err != nil || format != "%s" {
			return true
		}

		startLine := fset.Position(call.Pos()).Line
		endLine := fset.Position(call.End()).Line
		if changedLines != nil && !overlapsChanged(startLine, endLine, changedLines) {
			return true
		}
		findings = append(findings, fmt.Sprintf(`%s:%d: use errors.New instead of fmt.Errorf("%%s", ...)`, rel, startLine))
		return true
	})

	return findings, nil
}

func overlapsChanged(startLine, endLine int, changedLines map[int]bool) bool {
	for line := startLine; line <= endLine; line++ {
		if changedLines[line] {
			return true
		}
	}
	return false
}
