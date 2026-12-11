// 状態ディレクトリの形式バージョン
package schema

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const fileName = "schema-version"

// バージョンnからn+1への移行
type Migration func(dir string) error

// migrations[i]はi+1からi+2, ファイルなしは1扱い
func Ensure(dir string, migrations []Migration) error {
	current := len(migrations) + 1
	path := filepath.Join(dir, fileName)
	v := 1
	b, err := os.ReadFile(path)
	exists := err == nil
	switch {
	case exists:
		v, err = strconv.Atoi(strings.TrimSpace(string(b)))
		if err != nil || v < 1 {
			return fmt.Errorf("invalid %s: %q", path, b)
		}
	case !errors.Is(err, os.ErrNotExist):
		return err
	}
	if v > current {
		return fmt.Errorf("state dir %s has schema version %d, this release supports up to %d, run a newer release", dir, v, current)
	}
	if v == current && exists {
		return nil
	}
	for ; v < current; v++ {
		if err := migrations[v-1](dir); err != nil {
			return fmt.Errorf("migrate state dir %s from schema version %d: %w", dir, v, err)
		}
		if err := write(path, v+1); err != nil {
			return err
		}
	}
	return write(path, current)
}

func write(path string, v int) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(strconv.Itoa(v)+"\n"), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
