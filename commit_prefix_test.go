// SPDX-License-Identifier: MIT

package git

import (
	"bytes"
	"crypto/sha1"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"testing"
)

func TestConformanceCommitPrefixCollisions(t *testing.T) {
	for _, name := range []string{"blob", "tree", "tag-same", "tag-other", "tag-pair", "nested-tag", "commit"} {
		t.Run(name, func(t *testing.T) {
			f := newFx(t)
			blob := f.writeBlob([]byte("base\n"))
			target := f.commit("prefix target")
			other := f.commit("other target")
			tree := f.git("rev-parse", "HEAD^{tree}")
			anchor := target
			var unique string
			const tagger = "\ntagger A <a@example.com> 1700000000 +0000\n\n"
			typ := name
			var head, tail string
			switch name {
			case "tree":
				head, tail = "100644 file-", "\x00"+string(blob[:])
			case "nested-tag":
				inner := f.gitIn([]byte("object "+target+"\ntype commit\ntag inner"+tagger+"inner\n"),
					"hash-object", "-w", "-t", "tag", "--stdin")
				unique = f.gitIn([]byte("object "+inner+"\ntype tag\ntag outer"+tagger+"outer\n"),
					"hash-object", "-w", "-t", "tag", "--stdin")
			case "tag-same", "tag-other", "tag-pair":
				typ = "tag"
				if name == "tag-pair" {
					anchor = f.gitIn([]byte("object "+target+"\ntype commit\ntag inner"+tagger+"inner\n"),
						"hash-object", "-w", "-t", "tag", "--stdin")
				}
				pointed := target
				if name != "tag-same" {
					pointed = other
				}
				head = "object " + pointed + "\ntype commit\ntag collision" + tagger
				tail = "\n"
			case "commit":
				head = "tree " + tree + "\nauthor A <a@example.com> 1700000000 +0000\ncommitter A <a@example.com> 1700000000 +0000\n\n"
				tail = "\n"
			}
			prefix := anchor[:4]
			var collision string
			if unique != "" {
				prefix = unique[:39]
			} else {
				key, err := strconv.ParseUint(prefix, 16, 16)
				if err != nil {
					t.Fatal(err)
				}
				// Search in memory; only write the object that hits the prefix.
				for i := 0; i < 1<<20; i++ {
					body := head + strconv.Itoa(i) + tail
					id := sha1.Sum([]byte(fmt.Sprintf("%s %d\x00%s", typ, len(body), body)))
					if id[0] == byte(key>>8) && id[1] == byte(key) {
						collision = f.gitIn([]byte(body), "hash-object", "-w", "-t", typ, "--stdin")
						break
					}
				}
				if collision == "" || collision == anchor || collision[:4] != prefix {
					t.Fatalf("invalid collision %q for %s", collision, anchor)
				}
			}
			for _, layout := range []string{"loose", "packed"} {
				t.Run(layout, func(t *testing.T) {
					if layout == "packed" {
						// Keep the unreferenced colliding object in the pack.
						runGit(t, f.root(), nil, f.env(), "repack", "-adkq")
						runGit(t, f.root(), nil, f.env(), "prune-packed")
					}
					r, err := Open(f.work)
					if err != nil {
						t.Fatal(err)
					}
					t.Cleanup(func() { _ = r.Close() })
					if unique != "" {
						for _, rev := range []string{prefix, unique} {
							if got, err := r.ResolveCommitPrefix(rev); err != nil || got.String() != target {
								t.Errorf("ResolveCommitPrefix(%s) = %s, %v; want %s", rev, got, err, target)
							}
						}
						return
					}
					if got, err := r.ResolvePrefix(prefix); !errors.Is(err, ErrAmbiguous) || !got.IsZero() {
						t.Fatalf("ResolvePrefix(%s) = %s, %v; want zero ID and ErrAmbiguous", prefix, got, err)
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
	cmd := execCommand(dir, r.Dir(), "rev-parse", "--verify", "-q", prefix+"^{commit}")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, gitErr := cmd.Output()
	var exitErr *exec.ExitError
	if gitErr != nil && (!errors.As(gitErr, &exitErr) || exitErr.ExitCode() != 1) {
		t.Fatalf("git rev-parse --verify -q %s^{commit}: %v; stderr: %q", prefix, gitErr, stderr.String())
	}
	want := strings.TrimSpace(string(out))
	got, err := r.ResolveCommitPrefix(prefix)
	if err != nil && !got.IsZero() {
		t.Errorf("ResolveCommitPrefix(%s) = %s, %v; want zero ID on error", prefix, got, err)
	}
	if gitErr != nil {
		if !errors.Is(err, ErrAmbiguous) {
			t.Errorf("ResolveCommitPrefix(%s) = %s, %v; git exited 1 (stderr: %q), want ErrAmbiguous", prefix, got, err, stderr.String())
		}
	} else if err != nil || got.String() != want {
		t.Errorf("ResolveCommitPrefix(%s) = %s, %v; git returned %s", prefix, got, err, want)
	}
}
