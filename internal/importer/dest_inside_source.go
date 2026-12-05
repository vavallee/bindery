package importer

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
)

// ErrDestInsideSource marks a directory placement whose destination sits inside
// the source directory. Callers can test for it with errors.Is; the wrapped
// message names both paths.
var ErrDestInsideSource = errors.New("destination is inside the source directory")

// dirContains reports whether p is lexically nested strictly inside dir. Purely
// path-based (the destination normally does not exist yet), matching how the
// rest of the importer reasons about containment. The reorganize preview and
// the inner copy walk use this cheap form; the entry-point guards below use
// checkDestNotInsideSource, which additionally resolves symlinks.
func dirContains(dir, p string) bool {
	rel, err := filepath.Rel(filepath.Clean(dir), filepath.Clean(p))
	if err != nil || rel == "." {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// checkDestNotInsideSource rejects a directory move/copy/hardlink whose
// destination lands inside the source tree (#1809).
//
// The kernel refuses a rename into a subdirectory of the source, so such a
// placement always falls through to the recursive copy path — and that walk
// reads the source while the destination it is creating grows inside it, so it
// descends into its own output and never terminates, filling the disk with
// nested directories until the process is killed. A reorganize that moves
// /library/Author/Title into /library/Author/Title/Title (a series folder named
// after the book), or a placement of the flat folder /library/Author into
// /library/Author/Book, hits exactly this shape.
//
// Both paths are resolved to absolute, symlink-free form before comparing, and
// the comparison runs on path component boundaries, so /library/Author/Book is
// not treated as containing /library/Author/BookTwo.
//
// src == dst is deliberately NOT rejected here: it is a distinct case (nothing
// to move), and the callers' pre-existing "destination already exists" check
// already reports it, which is also how the reorganize layer classifies a
// same-path move (ReorgStatusNoop) before it ever reaches these primitives.
func checkDestNotInsideSource(op, src, dst string) error {
	rsrc, rdst := resolveForContainment(src), resolveForContainment(dst)
	if nested(rsrc, rdst) || nested(strings.ToLower(rsrc), strings.ToLower(rdst)) {
		return fmt.Errorf("cannot %s %q into %q: %w; choose a destination that is not nested under the source folder", op, src, dst, ErrDestInsideSource)
	}
	return nil
}

// nested reports whether dst lies strictly inside src, comparing on path
// component boundaries.
//
// Called twice by checkDestNotInsideSource: once on the resolved paths and once
// lowercased. The filesystem decides what "same directory" means and this code
// cannot see which one it is standing on — on APFS or a Windows bind mount
// /library/Author and /library/author are one directory, so a template that
// differs from the source only in case produces exactly the nesting the guard
// exists to refuse, and the exact comparison walks straight past it.
//
// EvalSymlinks does not normalise case, so resolving does not cover this.
//
// On a case-sensitive filesystem the extra pass costs one thing: a move between
// two genuinely distinct directories whose paths differ only in case is
// refused. That is a pathological library layout, and refusing it is the safe
// direction — the alternative is filling the disk.
func nested(src, dst string) bool {
	if src == dst {
		// Not nesting. A same-path move is a distinct case with nothing to do,
		// reported by the callers' existing "destination already exists" check
		// and by the reorganize layer as a noop.
		return false
	}
	rel, err := filepath.Rel(src, dst)
	if err != nil {
		return false // different volumes: cannot be nested
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// resolveForContainment returns p in absolute, symlink-resolved form for the
// containment comparison. p need not exist: the deepest existing ancestor is
// resolved and the remaining (not yet created) components are re-joined, so a
// destination that has not been created yet still compares correctly against a
// source reached through a symlinked library root.
func resolveForContainment(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		abs = filepath.Clean(p)
	}
	cur, tail := abs, ""
	for {
		if resolved, rerr := filepath.EvalSymlinks(cur); rerr == nil {
			return filepath.Join(resolved, tail)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return abs
		}
		tail = filepath.Join(filepath.Base(cur), tail)
		cur = parent
	}
}
