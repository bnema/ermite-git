// SPDX-License-Identifier: MIT

package git

import (
	"crypto/sha1"
	"errors"
	"fmt"
	"strconv"
	"testing"
)

func TestConformanceCommitPrefixCollisions(t *testing.T) {
	for _, name := range []string{"blob", "tree", "tag-same", "tag-other", "commit"} {
		t.Run(name, func(t *testing.T) {
			f := newFx(t)
			blob := f.writeBlob([]byte("base\n"))
			target := f.commit("prefix target")
			other := f.commit("other target")
			tree := f.git("rev-parse", "HEAD^{tree}")
			prefix := target[:4]
			typ := name
			var head, tail string
			switch name {
			case "tree":
				head, tail = "100644 file-", "\x00"+string(blob[:])
			case "tag-same", "tag-other":
				typ = "tag"
				pointed := target
				if name == "tag-other" {
					pointed = other
				}
				head = "object " + pointed + "\ntype commit\ntag collision\ntagger A <a@example.com> 1700000000 +0000\n\n"
				tail = "\n"
			case "commit":
				head = "tree " + tree + "\nauthor A <a@example.com> 1700000000 +0000\ncommitter A <a@example.com> 1700000000 +0000\n\n"
				tail = "\n"
			}
			key, err := strconv.ParseUint(prefix, 16, 16)
			if err != nil {
				t.Fatal(err)
			}
			// Search in memory; only write the object that hits the prefix.
			var collision string
			for i := 0; i < 1<<20; i++ {
				body := head + strconv.Itoa(i) + tail
				id := sha1.Sum([]byte(fmt.Sprintf("%s %d\x00%s", typ, len(body), body)))
				if id[0] == byte(key>>8) && id[1] == byte(key) {
					collision = f.gitIn([]byte(body), "hash-object", "-w", "-t", typ, "--stdin")
					break
				}
			}
			if collision == "" || collision == target || collision[:4] != prefix {
				t.Fatalf("invalid collision %q for %s", collision, target)
			}
			for _, layout := range []string{"loose", "packed"} {
				t.Run(layout, func(t *testing.T) {
					if layout == "packed" {
						// Keep the unreferenced colliding object in the pack.
						f.git("repack", "-adkq")
						f.git("prune-packed")
					}
					r, err := Open(f.work)
					if err != nil {
						t.Fatal(err)
					}
					t.Cleanup(func() { _ = r.Close() })
					if _, err := r.ResolvePrefix(prefix); !errors.Is(err, ErrAmbiguous) {
						t.Fatalf("ResolvePrefix(%s): %v, want ErrAmbiguous", prefix, err)
					}
					compareCommitPrefix(t, r, f.root(), prefix)
					// A longer prefix of the tag should return the commit, not the tag ID.
					if typ == "tag" {
						compareCommitPrefix(t, r, f.root(), collision[:39])
						compareCommitPrefix(t, r, f.root(), collision)
					}
				})
			}
		})
	}
}

// The caller supplies a prefix known to match at least one commit-ish object.
func compareCommitPrefix(t *testing.T, r *Repo, dir, prefix string) {
	t.Helper()
	want, gitErr := gitOutput(t, dir, r.Dir(), "rev-parse", "--verify", "-q", prefix+"^{commit}")
	got, err := r.ResolveCommitPrefix(prefix)
	if gitErr != nil {
		if !errors.Is(err, ErrAmbiguous) {
			t.Errorf("ResolveCommitPrefix(%s) = %s, %v; git failed (%v), want ErrAmbiguous", prefix, got, err, gitErr)
		}
	} else if err != nil || got.String() != want {
		t.Errorf("ResolveCommitPrefix(%s) = %s, %v; git returned %s", prefix, got, err, want)
	}
}
