package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func initTestRepo(t *testing.T, baseSource string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	mustGit(t, dir, "init", "-q")
	mustGit(t, dir, "config", "user.name", "test")
	mustGit(t, dir, "config", "user.email", "test@example.com")
	mustWrite(t, filepath.Join(dir, "base.go"), baseSource)
	mustGit(t, dir, "add", "base.go")
	mustGit(t, dir, "commit", "-q", "-m", "base")
	base := strings.TrimSpace(mustGit(t, dir, "rev-parse", "HEAD"))
	return dir, base
}

func mustGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, out)
	}
	return string(out)
}

func mustWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestCheckRepoMissingBaseFails(t *testing.T) {
	dir, _ := initTestRepo(t, "package p\n")
	if _, err := checkRepo(dir, "deadbeefdeadbeefdeadbeefdeadbeefdeadbeef"); err == nil {
		t.Fatal("expected error for missing base commit")
	}
}

func TestCheckRepoPreExistingIgnored(t *testing.T) {
	dir, base := initTestRepo(t, `package p

import "fmt"

func preExisting(s string) error {
	return fmt.Errorf("%s", s)
}
`)
	findings, err := checkRepo(dir, base)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(findings) != 0 {
		t.Fatalf("expected 0 findings, got %v", findings)
	}
}

func TestCheckRepoDetectsTrackedAndUntracked(t *testing.T) {
	cases := []struct {
		name string
		src  string
	}{
		{
			name: "double-quoted",
			src: `package p

import "fmt"

func bad(s string) error {
	return fmt.Errorf("%s", s)
}
`,
		},
		{
			name: "raw-string",
			src: "package p\n\nimport \"fmt\"\n\nfunc bad(s string) error {\n\treturn fmt.Errorf(`%s`, s)\n}\n",
		},
		{
			name: "multiline",
			src: `package p

import "fmt"

func bad(s string) error {
	return fmt.Errorf(
		"%s",
		s,
	)
}
`,
		},
	}

	for _, tc := range cases {
		for _, tracked := range []bool{false, true} {
			mode := "untracked"
			if tracked {
				mode = "tracked"
			}
			t.Run(tc.name+"/"+mode, func(t *testing.T) {
				dir, base := initTestRepo(t, "package p\n")
				mustWrite(t, filepath.Join(dir, "bad.go"), tc.src)
				if tracked {
					mustGit(t, dir, "add", "bad.go")
				}
				findings, err := checkRepo(dir, base)
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if len(findings) != 1 {
					t.Fatalf("expected 1 finding, got %v", findings)
				}
			})
		}
	}
}

func TestCheckRepoIgnoresStringsAndComments(t *testing.T) {
	src := "package p\n\nimport (\n\t\"errors\"\n\t\"fmt\"\n)\n\n/*\nfmt.Errorf(\"%s\", s)\n*/\nfunc good(a, b string) (string, error) {\n\texample := `fmt.Errorf(\"%s\", s)`\n\tquoted := \"fmt.Errorf(\\\"%s\\\", s)\"\n\tif a != \"\" {\n\t\treturn example + quoted, fmt.Errorf(\"%s: %s\", a, b)\n\t}\n\treturn example, errors.New(b)\n}\n"

	for _, tracked := range []bool{false, true} {
		mode := "untracked"
		if tracked {
			mode = "tracked"
		}
		t.Run(mode, func(t *testing.T) {
			dir, base := initTestRepo(t, "package p\n")
			mustWrite(t, filepath.Join(dir, "good.go"), src)
			if tracked {
				mustGit(t, dir, "add", "good.go")
			}
			findings, err := checkRepo(dir, base)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(findings) != 0 {
				t.Fatalf("expected 0 findings, got %v", findings)
			}
		})
	}
}
