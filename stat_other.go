// SPDX-License-Identifier: MIT

//go:build !(linux || darwin || freebsd || openbsd || netbsd || dragonfly)

package git

import (
	"errors"
	"io"
	"os"
)

// statNul is os.Stat or os.Lstat where there is no stat system call to make
// directly.
func statNul(nul []byte, lstat bool, st *fileStat) error {
	path := string(nul[:len(nul)-1])
	var fi os.FileInfo
	var err error
	if lstat {
		fi, err = os.Lstat(path)
	} else {
		fi, err = os.Stat(path)
	}
	*st = fileStat{}
	if err != nil {
		if isNotExist(err) {
			return nil
		}
		return err
	}
	*st = fileStat{exists: true, isDir: fi.IsDir(), size: fi.Size(), mtime: fi.ModTime().UnixNano(), ino: fileIno(fi)}
	return nil
}

var (
	errSymlink = errors.New("is a symbolic link")
	errSpecial = errors.New("is not a regular file")
)

func isSymlinkErrno(err error) bool { return err == errSymlink }

func isSpecialErrno(err error) bool { return err == errSpecial }

// rawFile is an open file.
type rawFile struct{ f *os.File }

// special reports whether f is neither a regular file nor a directory.
func (f rawFile) special() (bool, error) {
	fi, err := f.f.Stat()
	if err != nil {
		return false, err
	}
	return !fi.Mode().IsRegular() && !fi.IsDir(), nil
}

// openNul opens the file read-only, unless it is a symbolic link or a special
// file: opening a FIFO would block.
func openNul(nul []byte) (rawFile, error) {
	path := string(nul[:len(nul)-1])
	if fi, err := os.Lstat(path); err != nil {
		return rawFile{}, err
	} else if fi.Mode()&os.ModeSymlink != 0 {
		return rawFile{}, errSymlink
	} else if !fi.Mode().IsRegular() && !fi.IsDir() {
		return rawFile{}, errSpecial
	}
	f, err := os.Open(path)
	return rawFile{f}, err
}

// read returns io.EOF at the end of the file.
func (f rawFile) read(p []byte) (int, error) {
	n, err := f.f.Read(p)
	if n > 0 && errors.Is(err, io.EOF) {
		err = nil
	}
	return n, err
}

func (f rawFile) close() { _ = f.f.Close() }

func isNotExistErrno(err error) bool { return isNotExist(err) }

func openError(_ []byte, err error) error { return err }
