package similarity

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"gorm.io/gorm"

	"github.com/photoprism/photoprism/internal/entity"
)

const shortcutDirectory = "windows-shortcuts"

type ShortcutCopy struct {
	Original, Copy, Hash string
	Bytes                int64
}

type ShortcutResult struct {
	Status, Reason string
	Bytes          int64
}

// ShortcutCopies returns separately stored copies with an active indexed original.
// Independently indexed files may have their own albums and metadata and are kept.
func ShortcutCopies(db *gorm.DB, hash string) ([]ShortcutCopy, error) {
	var owners []struct{ FileHash, FileName string }
	query := sourceQuery(db).Select("files.file_hash, files.file_name").
		Where("files.file_hash <> ''").
		Order("CASE WHEN files.media_type = photos.photo_type THEN 0 ELSE 1 END,files.file_primary DESC,files.id")
	if hash != "" {
		query = query.Where("files.file_hash = ?", hash)
	}
	if err := query.Scan(&owners).Error; err != nil {
		return nil, err
	}
	byHash := make(map[string]string, len(owners))
	for _, owner := range owners {
		if _, ok := byHash[owner.FileHash]; !ok {
			byHash[owner.FileHash] = owner.FileName
		}
	}
	var copies []entity.Duplicate
	query = db.Model(&entity.Duplicate{}).Where("duplicates.file_root = ?", entity.RootOriginals).
		Where("NOT EXISTS (SELECT 1 FROM files WHERE files.file_root = duplicates.file_root AND files.file_name = duplicates.file_name)").
		Order("duplicates.file_hash, duplicates.file_name")
	if hash != "" {
		query = query.Where("duplicates.file_hash = ?", hash)
	}
	if err := query.Find(&copies).Error; err != nil {
		return nil, err
	}
	items := make([]ShortcutCopy, 0, len(copies))
	for _, copy := range copies {
		if original := byHash[copy.FileHash]; original != "" && original != copy.FileName {
			items = append(items, ShortcutCopy{original, copy.FileName, copy.FileHash, copy.FileSize})
		}
	}
	return items, nil
}

func WindowsShortcutsReady(storage string) bool {
	info, err := os.Stat(filepath.Join(storage, shortcutDirectory, "ready"))
	return err == nil && time.Since(info.ModTime()) < 30*time.Second
}

// ReplaceShortcutCopies sends an already confirmed batch to the worker on the Windows host.
func ReplaceShortcutCopies(ctx context.Context, storage string, copies []ShortcutCopy) ([]ShortcutResult, error) {
	if !WindowsShortcutsReady(storage) {
		return nil, errors.New("Windows shortcut worker is unavailable")
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, err
	}
	dir := filepath.Join(storage, shortcutDirectory)
	stem := filepath.Join(dir, hex.EncodeToString(nonce[:]))
	request := stem + ".request"
	reply := stem + ".response"
	payload, err := json.Marshal(struct{ Pairs []ShortcutCopy }{copies})
	if err != nil {
		return nil, err
	}
	if err = os.WriteFile(stem+".tmp", payload, 0600); err != nil {
		return nil, err
	}
	defer os.Remove(stem + ".tmp")
	if err = os.Rename(stem+".tmp", request); err != nil {
		return nil, err
	}
	defer os.Remove(request)
	deadline := time.NewTimer(90 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(350 * time.Millisecond)
	defer ticker.Stop()
	for {
		data, err := os.ReadFile(reply)
		if err == nil {
			defer os.Remove(reply)
			var response struct {
				Results []ShortcutResult
				Error   bool
			}
			if err := json.Unmarshal(data, &response); err != nil || response.Error || len(response.Results) != len(copies) {
				return nil, errors.New("Windows shortcut worker did not complete the batch")
			}
			return response.Results, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-deadline.C:
			return nil, fmt.Errorf("Windows shortcut worker timed out")
		case <-ticker.C:
		}
	}
}

// CurrentShortcutCopies verifies the catalog still agrees with the preview.
func CurrentShortcutCopies(db *gorm.DB, copies []ShortcutCopy) ([]bool, error) {
	names := make([]string, 0, 2*len(copies))
	for _, copy := range copies {
		names = append(names, copy.Original, copy.Copy)
	}
	var rows []struct{ FileName, FileHash string }
	if err := sourceQuery(db).Select("files.file_name, files.file_hash").
		Where("files.file_name IN ?", names).Scan(&rows).Error; err != nil {
		return nil, err
	}
	owners := make(map[string]string, len(rows))
	for _, row := range rows {
		owners[row.FileName] = row.FileHash
	}
	var registered []entity.Duplicate
	if err := db.Where("duplicates.file_root = ? AND duplicates.file_name IN ?", entity.RootOriginals, names).
		Where("NOT EXISTS (SELECT 1 FROM files WHERE files.file_root = duplicates.file_root AND files.file_name = duplicates.file_name)").
		Find(&registered).Error; err != nil {
		return nil, err
	}
	hashes := make(map[string]string, len(registered))
	for _, copy := range registered {
		hashes[copy.FileName] = copy.FileHash
	}
	valid := make([]bool, len(copies))
	for i, copy := range copies {
		valid[i] = owners[copy.Original] == copy.Hash && hashes[copy.Copy] == copy.Hash
	}
	return valid, nil
}
