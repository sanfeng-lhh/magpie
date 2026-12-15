package plugin

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Retire the resource before replacing its account, even when the JS
// host is down. Only the owning plugin understands how to dispose of it.
func retireResources(key string) error {
	dir := AuthPath() + ".resources"
	info, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("invalid plugin resource directory")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	prefix := fmt.Sprintf("%x.", sha256.Sum256([]byte(key)))
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, prefix) || !(strings.HasSuffix(name, ".live") || strings.HasSuffix(name, ".pending")) {
			continue
		}
		retired := name[:strings.LastIndexByte(name, '.')] + ".retired"
		if err := os.Rename(filepath.Join(dir, name), filepath.Join(dir, retired)); err != nil {
			return err
		}
	}
	return nil
}
