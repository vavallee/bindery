package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// runnable returns the top-level functions in internal/db's _test.go files
// that `go test -run` selects by name: Test*, Fuzz* and Example*. The go tool
// requires the character after the prefix not to be a lowercase letter.
func runnable(t *testing.T) []string {
	t.Helper()
	files, err := filepath.Glob("../../internal/db/*_test.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("no internal/db test files found: %v", err)
	}
	var names []string
	fset := token.NewFileSet()
	for _, f := range files {
		af, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", f, err)
		}
		for _, d := range af.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Recv != nil {
				continue
			}
			for _, prefix := range []string{"Test", "Fuzz", "Example"} {
				rest, ok := strings.CutPrefix(fn.Name.Name, prefix)
				if !ok || (rest != "" && rest[0] >= 'a' && rest[0] <= 'z') {
					continue
				}
				names = append(names, fn.Name.Name)
			}
		}
	}
	sort.Strings(names)
	return names
}

// TestEveryDBTestRunsInExactlyOneShard is the guard: a test matching no
// pattern would never run under the race detector, and one matching two would
// run twice and waste the time the split exists to save. TestMain is excluded
// because the go tool never selects it with -run.
func TestEveryDBTestRunsInExactlyOneShard(t *testing.T) {
	names := runnable(t)
	if len(names) < 100 {
		t.Fatalf("found only %d runnable functions in internal/db; the parser is likely missing files", len(names))
	}
	res := make([]*regexp.Regexp, len(shards))
	skips := make([]*regexp.Regexp, len(shards))
	for i, s := range shards {
		res[i] = regexp.MustCompile(s.Pattern)
		if s.Skip != "" {
			skips[i] = regexp.MustCompile(s.Skip)
		}
	}
	for _, n := range names {
		if n == "TestMain" {
			continue
		}
		var hit []string
		for i, re := range res {
			if re.MatchString(n) && (skips[i] == nil || !skips[i].MatchString(n)) {
				hit = append(hit, shards[i].Name)
			}
		}
		switch len(hit) {
		case 1:
		case 0:
			t.Errorf("%s matches no shard in tools/dbshards/main.go; it would never run under the race detector", n)
		default:
			t.Errorf("%s matches several shards %v; it would run more than once", n, hit)
		}
	}
}

func TestShardNamesAreUnique(t *testing.T) {
	seen := map[string]bool{}
	for _, s := range shards {
		if seen[s.Name] {
			t.Errorf("duplicate shard name %q", s.Name)
		}
		seen[s.Name] = true
	}
}
