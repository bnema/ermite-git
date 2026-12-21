// SPDX-License-Identifier: MIT

//go:build linux || darwin || freebsd || openbsd || netbsd || dragonfly

package git

import (
	"errors"
	"net"
	"os"
	"strings"
	"syscall"
	"testing"
)

const refHex = "0123456789abcdef0123456789abcdef01234567"

func refRepo(t *testing.T) (*Repo, string) {
	t.Helper()
	g := t.TempDir() + "/repo.git"
	writeFile(t, g+"/HEAD", "ref: refs/heads/main\n")
	writeFile(t, g+"/refs/heads/main", refHex+"\n")
	writeFile(t, g+"/objects/pack/.keep", "")
	r, err := Open(g)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	return r, g
}

func refNames(t *testing.T, r *Repo, prefix string) []string {
	t.Helper()
	var names []string
	for ref, err := range r.Refs(prefix) {
		if err != nil {
			t.Fatalf("Refs(%q): %v", prefix, err)
		}
		names = append(names, ref.Name)
	}
	return names
}

func TestRefsPrefixStaysInRepository(t *testing.T) {
	r, g := refRepo(t)
	// Reading this directory would fail, unless the tests run as root.
	if err := os.Mkdir(g+"/../secret", 0); err != nil {
		t.Fatal(err)
	}
	for _, prefix := range []string{"refs/../../secret/", "refs/heads/../../../secret/x", "refs//heads/", "refs/./heads/", "refs/.hidden/", "refs/a\\b/", "refs/a\x00b/"} {
		if names := refNames(t, r, prefix); names != nil {
			t.Errorf("Refs(%q) = %v, want nothing", prefix, names)
		}
	}
	for _, prefix := range []string{"", "ref", "refs/", "refs/he", "refs/heads/", "refs/heads/ma"} {
		if names := refNames(t, r, prefix); len(names) != 1 || names[0] != "refs/heads/main" {
			t.Errorf("Refs(%q) = %v, want refs/heads/main", prefix, names)
		}
	}
}

func TestLooseRefSymlinkAndFIFO(t *testing.T) {
	r, g := refRepo(t)
	writeFile(t, g+"/../secret", "TOPSECRET password\n")
	writeFile(t, g+"/../id", refHex+"\n")
	for link, target := range map[string]string{
		"leak":    g + "/../secret",
		"outside": g + "/../id",
		"up":      "../../../id",
		"alias":   "refs/heads/main",
	} {
		if err := os.Symlink(target, g+"/refs/heads/"+link); err != nil {
			t.Fatal(err)
		}
	}
	if err := syscall.Mkfifo(g+"/refs/heads/fifo", 0o600); err != nil {
		t.Skip("mkfifo:", err)
	}
	// A relative path: a socket path is limited to about 100 bytes.
	t.Chdir(g + "/refs/heads")
	sock, err := net.Listen("unix", "socket")
	if err != nil {
		t.Skip("unix socket:", err)
	}
	t.Cleanup(func() { _ = sock.Close() })
	writeFile(t, g+"/refs/heads/bad", "TOPSECRET password\n")

	for _, name := range []string{"leak", "outside", "up", "fifo", "socket", "bad"} {
		_, err := r.LookupRef("refs/heads/" + name)
		if !errors.Is(err, ErrCorrupt) {
			t.Errorf("%s: err = %v, want ErrCorrupt", name, err)
		} else if strings.Contains(err.Error(), "TOPSECRET") {
			t.Errorf("%s: the error quotes the file: %v", name, err)
		}
	}
	// A link to a directory or to nothing is no ref: a lookup goes on.
	for link, target := range map[string]string{"dir": g + "/..", "dangling": g + "/../nothing"} {
		if err := os.Symlink(target, g+"/refs/tags-"+link); err != nil {
			t.Fatal(err)
		}
		if _, ok, err := r.LookupRefID("refs/tags-" + link); ok || err != nil {
			t.Errorf("%s: ok = %v, err = %v, want no ref", link, ok, err)
		}
	}
	// Git reads a link to a ref name as a symbolic ref.
	ref, err := r.LookupRef("refs/heads/alias")
	if err != nil || ref.Symref != "refs/heads/main" || ref.ID.String() != refHex {
		t.Errorf("alias = %+v, %v", ref, err)
	}
	if names := refNames(t, r, "refs/heads/"); strings.Join(names, " ") != "refs/heads/alias refs/heads/main" {
		t.Errorf("Refs = %v", names)
	}
}

func TestHeadSymlink(t *testing.T) {
	r, g := refRepo(t)
	if err := os.Remove(g + "/HEAD"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("refs/heads/main", g+"/HEAD"); err != nil {
		t.Fatal(err)
	}
	target, id, err := r.Head()
	if err != nil || target != "refs/heads/main" || id.String() != refHex {
		t.Errorf("Head = %q %s, %v", target, id, err)
	}
}

func TestPackedRefsSpecialAndUnquoted(t *testing.T) {
	r, g := refRepo(t)
	writeFile(t, g+"/../secret", "TOPSECRET password\n")
	if err := os.Symlink(g+"/../secret", g+"/packed-refs"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.LookupRef("refs/heads/none"); !errors.Is(err, ErrCorrupt) || strings.Contains(err.Error(), "TOPSECRET") {
		t.Errorf("link to a file: err = %v, want ErrCorrupt without its content", err)
	}
	if err := os.Remove(g + "/packed-refs"); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(g+"/packed-refs", 0o600); err != nil {
		t.Skip("mkfifo:", err)
	}
	if _, err := r.LookupRef("refs/heads/none"); !errors.Is(err, ErrCorrupt) {
		t.Errorf("FIFO: err = %v, want ErrCorrupt", err)
	}
}
