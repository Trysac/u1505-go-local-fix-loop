package golocalfixloop

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const maxFileBytes = 1 << 20 // largest file shown to the model or replaced by it

// check runs the checks and returns their output and whether they passed.
func (l *loop) check(ctx context.Context) (string, bool, error) {
	if l.cfg.CheckFunc != nil {
		out, code, err := l.cfg.CheckFunc(ctx, l.dir)
		return out, err == nil && code == 0, err
	}
	command := strings.Fields(l.cfg.CheckCommand)
	cmd := exec.CommandContext(ctx, command[0], command[1:]...)
	cmd.Dir = l.dir
	cmd.WaitDelay = 2 * time.Second // children of a killed command may keep its output open
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	if ctx.Err() != nil {
		return out.String(), false, ctx.Err()
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return out.String(), false, nil
	}
	if err != nil {
		return out.String(), false, fmt.Errorf("check command: %w", err)
	}
	return out.String(), true, nil
}

// write replaces an editable file and reports whether its content changed.
func (l *loop) write(e editRequest) (bool, error) {
	path := filepath.Clean(e.Path)
	if !slices.Contains(l.editable, path) {
		return false, ErrFileNotEditable
	}
	current, exists, err := l.read(path)
	if err != nil {
		return false, err
	}
	if exists && current == e.Content {
		return false, nil
	}
	if len(e.Content) > maxFileBytes {
		return false, fmt.Errorf("new content is larger than %d bytes", maxFileBytes)
	}
	full := filepath.Join(l.dir, path)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return false, err
	}
	if err := os.WriteFile(full, []byte(e.Content), 0o644); err != nil {
		return false, err
	}
	return true, nil
}

// read returns the content of an editable file and whether it exists. It refuses anything that is
// not a regular file reached through real directories, so a link cannot lead out of the repository.
func (l *loop) read(path string) (string, bool, error) {
	full := l.dir
	parts := strings.Split(path, string(filepath.Separator))
	for i, part := range parts {
		full = filepath.Join(full, part)
		info, err := os.Lstat(full)
		if errors.Is(err, fs.ErrNotExist) {
			return "", false, nil
		}
		if err != nil {
			return "", false, err
		}
		last := i == len(parts)-1
		if (last && !info.Mode().IsRegular()) || (!last && !info.IsDir()) {
			return "", false, errors.New("not a regular file inside the repository")
		}
		if last && info.Size() > maxFileBytes {
			return "", false, fmt.Errorf("file is larger than %d bytes", maxFileBytes)
		}
	}
	data, err := os.ReadFile(full)
	return string(data), err == nil, err
}

// copyTree copies directories, regular files and symbolic links from src into the existing dst.
// Links are copied as links and never followed.
func copyTree(ctx context.Context, src, dst string) error {
	return copyDir(ctx, src, dst, dst)
}

// copyDir copies the entries of src into dst and leaves out skip, because the temporary directory
// may be inside the repository.
func copyDir(ctx context.Context, src, dst, skip string) error {
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		from, to := filepath.Join(src, entry.Name()), filepath.Join(dst, entry.Name())
		if from == skip {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		switch {
		case info.IsDir():
			if err = os.MkdirAll(to, info.Mode().Perm()|0o700); err == nil {
				err = copyDir(ctx, from, to, skip)
			}
		case info.Mode()&fs.ModeSymlink != 0:
			var link string
			if link, err = os.Readlink(from); err == nil {
				err = os.Symlink(link, to)
			}
		case info.Mode().IsRegular():
			err = copyFile(from, to, info)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// copyFile copies the regular file that was listed as info. It refuses a file that was replaced
// since then, for example by a link that leads out of the repository.
func copyFile(src, dst string, info fs.FileInfo) (err error) {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	opened, err := in.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(info, opened) {
		return fmt.Errorf("%s was replaced while it was copied", src)
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm()|0o600)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, out.Close()) }()
	_, err = io.Copy(out, in)
	return err
}
