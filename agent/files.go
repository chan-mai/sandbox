package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"time"
)

type fileEntry struct {
	Name     string    `json:"name"`
	Path     string    `json:"path,omitempty"`
	Type     string    `json:"type"`
	Size     int64     `json:"size"`
	Mode     string    `json:"mode"`
	Modified time.Time `json:"modified"`
	Target   string    `json:"target,omitempty"`
}

func fileType(m fs.FileMode) string {
	switch {
	case m.IsDir():
		return "directory"
	case m&fs.ModeSymlink != 0:
		return "symlink"
	case m.IsRegular():
		return "file"
	default:
		return "other"
	}
}

func newEntry(path string, fi fs.FileInfo) fileEntry {
	e := fileEntry{
		Name:     fi.Name(),
		Type:     fileType(fi.Mode()),
		Size:     fi.Size(),
		Mode:     fmt.Sprintf("%04o", fi.Mode().Perm()),
		Modified: fi.ModTime().UTC(),
	}
	if e.Type == "symlink" {
		e.Target, _ = os.Readlink(path)
	}
	return e
}

func queryPath(r *http.Request) (string, error) {
	p := r.URL.Query().Get("path")
	if !filepath.IsAbs(p) {
		return "", errBadRequest("path must be an absolute path")
	}
	return filepath.Clean(p), nil
}

func (s *server) getFile(w http.ResponseWriter, r *http.Request) {
	p, err := queryPath(r)
	if err != nil {
		s.writeError(w, err)
		return
	}
	// FIFO等のopen時ブロック回避
	fi, err := os.Stat(p)
	if err != nil {
		s.writeError(w, err)
		return
	}
	if !fi.IsDir() && !fi.Mode().IsRegular() {
		s.writeError(w, errBadRequest("not a regular file or directory"))
		return
	}
	if !fi.IsDir() {
		f, err := os.Open(p)
		if err != nil {
			s.writeError(w, err)
			return
		}
		defer f.Close()
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		http.ServeContent(w, r, "", fi.ModTime(), f)
		return
	}
	ents, err := os.ReadDir(p)
	if err != nil {
		s.writeError(w, err)
		return
	}
	list := make([]fileEntry, 0, len(ents))
	for _, ent := range ents {
		info, err := ent.Info()
		if err != nil {
			continue
		}
		list = append(list, newEntry(filepath.Join(p, ent.Name()), info))
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *server) stat(w http.ResponseWriter, r *http.Request) {
	p, err := queryPath(r)
	if err != nil {
		s.writeError(w, err)
		return
	}
	fi, err := os.Lstat(p)
	if err != nil {
		s.writeError(w, err)
		return
	}
	e := newEntry(p, fi)
	e.Path = p
	writeJSON(w, http.StatusOK, e)
}

func (s *server) putFile(w http.ResponseWriter, r *http.Request) {
	p, err := queryPath(r)
	if err != nil {
		s.writeError(w, err)
		return
	}
	q := r.URL.Query()
	switch q.Get("type") {
	case "", "file":
	case "directory":
		if err := os.MkdirAll(p, 0o755); err != nil {
			s.writeError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	default:
		s.writeError(w, errBadRequest("type must be file or directory"))
		return
	}
	var mode fs.FileMode = 0o644
	if v := q.Get("mode"); v != "" {
		n, err := strconv.ParseUint(v, 8, 32)
		if err != nil || n > 0o777 {
			s.writeError(w, errBadRequest("mode must be an octal permission such as 0644"))
			return
		}
		mode = fs.FileMode(n)
	}
	if err := writeFileAtomic(p, r.Body, mode, q.Get("mode") != ""); err != nil {
		s.writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// 既存ファイルの権限, 所有者維持
func writeFileAtomic(p string, body io.Reader, mode fs.FileMode, explicitMode bool) error {
	uid, gid := -1, -1
	if fi, err := os.Stat(p); err == nil {
		if fi.IsDir() {
			return fmt.Errorf("%s: %w", p, syscall.EISDIR)
		}
		if !explicitMode {
			mode = fi.Mode().Perm()
		}
		if st, ok := fi.Sys().(*syscall.Stat_t); ok {
			uid, gid = int(st.Uid), int(st.Gid)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	dir := filepath.Dir(p)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(p)+".tmp-*")
	if err != nil {
		return err
	}
	_, err = io.Copy(tmp, body)
	if err == nil {
		err = tmp.Chmod(mode)
	}
	if err == nil && uid >= 0 {
		err = tmp.Chown(uid, gid)
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), p)
	}
	if err != nil {
		os.Remove(tmp.Name())
	}
	return err
}

func (s *server) deleteFile(w http.ResponseWriter, r *http.Request) {
	p, err := queryPath(r)
	if err != nil {
		s.writeError(w, err)
		return
	}
	if p == "/" {
		s.writeError(w, errBadRequest("refusing to delete /"))
		return
	}
	if _, err := os.Lstat(p); err != nil {
		s.writeError(w, err)
		return
	}
	if r.URL.Query().Get("recursive") == "true" {
		err = os.RemoveAll(p)
	} else {
		err = os.Remove(p)
	}
	if err != nil {
		s.writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
