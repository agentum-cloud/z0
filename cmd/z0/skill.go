// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"

	"github.com/agentum-cloud/z0/internal/generate"
	"github.com/agentum-cloud/z0/skills"
)

// skillPaths is where a coding agent looks for the skill in an application: Claude Code in the second, the others in the first. Two files and no link, which
// not every machine has.
var skillPaths = []string{".agents/skills/z0-business-app/SKILL.md", ".claude/skills/z0-business-app/SKILL.md"}

// itsOwn is the line by which a file at one of the two paths is z0's to write again. Each skill that z0 brings has it, and a file without it is somebody's own.
var itsOwn = []byte("`go generate ./...` writes this file again")

// claimSkill says that dir, whose .agents and .claude may be somebody's already, can take the skill, and gives what takes away the files and the directories
// that are not there yet. A skill that is there stays, whosever it is. No link that leads out of dir, or to nothing, is followed.
func claimSkill(dir string) (undo func() error, err error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	var absent []string // each below the directory it is in
	for _, file := range skillPaths {
		for at := file; at != "."; at = path.Dir(at) {
			_, err := root.Stat(at)
			if err == nil {
				break
			}
			if _, itself := root.Lstat(at); !errors.Is(err, fs.ErrNotExist) || !errors.Is(itself, fs.ErrNotExist) {
				return nil, refusal(at + " cannot be used in " + dir + " (" + err.Error() + "): nothing written")
			}
			absent = append(absent, at)
		}
	}
	return func() error {
		root, err := os.OpenRoot(dir)
		if err != nil {
			return err
		}
		defer func() { _ = root.Close() }()
		for _, at := range absent {
			e := root.Remove(at) // a directory into which somebody has put something meanwhile stays
			if path.Base(at) == "SKILL.md" && !errors.Is(e, fs.ErrNotExist) {
				err = errors.Join(err, e)
			}
		}
		return err
	}, nil
}

// writeSkill writes the skill into a new application, where none is.
func writeSkill(dir string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	for _, file := range skillPaths {
		if err := root.MkdirAll(path.Dir(file), 0o755); err != nil {
			return err
		}
		if err := newSkill(root, file); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
	}
	return nil
}

// newSkill makes the file at, and is fs.ErrExist where anything is there, a link too.
func newSkill(root *os.Root, at string) error {
	f, err := root.OpenFile(at, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, err = f.Write(skills.BusinessApp)
	return errors.Join(err, f.Close())
}

// keepSkill brings each skill that lies beside the go.mod of the package arg to the one of this program, which is z0 at version, and makes none: who deleted
// it does not want it. It says what it leaves and is no error then, for the skill is no part of the program: one that is not of z0 ([itsOwn]), a tree that may
// not be written, a link in the place of the file or out of the application, a z0 that is not the one of go.mod (go run ...@latest generate).
func keepSkill(arg, version string, stdout, stderr io.Writer) {
	dir, _, err := generate.Module(arg)
	if err != nil {
		return // no application
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		say(stderr, "z0:", err)
		return
	}
	defer func() { _ = root.Close() }()
	mod, _ := root.ReadFile("go.mod")
	ours := regexp.MustCompile(`(?m)^(?:require)?[ \t]+` + regexp.QuoteMeta(repo+" "+version) + `(?:\s|$)`).Match(mod)
	for _, file := range skillPaths {
		have, unread := os.ReadFile(filepath.Join(dir, file))         // #nosec G304 -- through any link: what is absent or right needs no word
		lines := bytes.ReplaceAll(have, []byte("\r\n"), []byte("\n")) // as git may check it out
		if errors.Is(unread, fs.ErrNotExist) || unread == nil && bytes.Equal(lines, skills.BusinessApp) {
			continue
		}
		info, err := root.Lstat(file)
		switch {
		case err != nil:
		case !info.Mode().IsRegular():
			err = errors.New("something else lies in the place of the file")
		case unread != nil:
			err = unread
		case !bytes.Contains(have, itsOwn):
			err = errors.New("it is not the skill that z0 writes")
		case !ours:
			err = errors.New("this is z0 " + version + ", and go.mod has another")
		default: // beside it and then in its place: never half a file, and one copied from the module cache may not be written
			next := file + "." + randomHex(16)
			if err = newSkill(root, next); err == nil {
				err = root.Rename(next, file)
			}
			if err != nil {
				_ = root.Remove(next)
			}
		}
		if err != nil {
			say(stderr, file+": left as it is:", err)
			continue
		}
		say(stdout, file+": written for this z0")
	}
}
