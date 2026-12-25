package infrastructure

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

var ErrFileTooLarge = errors.New("file too large")

// localFileStorage keeps private files on disk. Its directory must not be
// served publicly: access is checked by the usecases.
type localFileStorage struct {
	dir     string
	maxSize int64
}

func NewLocalFileStorage(dir string, maxSize int64) *localFileStorage {
	return &localFileStorage{dir: dir, maxSize: maxSize}
}

// Save stores everything read from src and returns its size. Nothing is left
// behind on failure.
func (s *localFileStorage) Save(key string, src io.Reader) (int64, error) {
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return 0, fmt.Errorf("create files dir: %w", err)
	}
	dst, err := os.OpenFile(s.path(key), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return 0, fmt.Errorf("create file: %w", err)
	}

	// One byte over the limit is enough to tell that the file is too large.
	size, err := io.Copy(dst, io.LimitReader(src, s.maxSize+1))
	if closeErr := dst.Close(); err == nil {
		err = closeErr
	}
	if err == nil && size > s.maxSize {
		err = ErrFileTooLarge
	}
	if err != nil {
		_ = os.Remove(s.path(key))
		return 0, fmt.Errorf("save file: %w", err)
	}
	return size, nil
}

func (s *localFileStorage) Open(key string) (io.ReadSeekCloser, error) {
	f, err := os.Open(s.path(key))
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("open file: %w", err)
	}
	return f, nil
}

func (s *localFileStorage) Delete(key string) error {
	if err := os.Remove(s.path(key)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("delete file: %w", err)
	}
	return nil
}

// ListOlder gives the keys of the files last written before the given time.
func (s *localFileStorage) ListOlder(before time.Time) ([]string, error) {
	entries, err := os.ReadDir(s.dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("list files: %w", err)
	}
	var keys []string
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue // deleted meanwhile, or not ours
		}
		if info.ModTime().Before(before) {
			keys = append(keys, entry.Name())
		}
	}
	return keys, nil
}

func (s *localFileStorage) path(key string) string {
	return filepath.Join(s.dir, filepath.Base(key))
}
