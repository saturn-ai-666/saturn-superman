package teststudio

import (
	"archive/zip"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ScanSourcePath indexes a source directory, file, or zip archive. It does
// not execute source code and does not upload anything; it only records
// lightweight hints used by case generation and the future assertion layer.
func ScanSourcePath(path string) (SourcePath, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return SourcePath{}, errors.New("source path is required")
	}
	info, err := os.Stat(path)
	if err != nil {
		return SourcePath{}, err
	}
	s := SourcePath{Path: path, AddedAt: time.Now()}
	if info.IsDir() {
		s.Kind = "directory"
		err = filepath.WalkDir(path, func(name string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if entry.IsDir() || shouldSkipSourcePath(name) {
				if entry.IsDir() && shouldSkipSourcePath(name) {
					return filepath.SkipDir
				}
				return nil
			}
			s.FileCount++
			classifySourceFile(&s, name)
			return nil
		})
		return s, err
	}
	if strings.EqualFold(filepath.Ext(path), ".zip") {
		return scanZipSource(path, s)
	}
	s.Kind = "file"
	classifySourceFile(&s, path)
	return s, nil
}

func scanZipSource(path string, s SourcePath) (SourcePath, error) {
	z, err := zip.OpenReader(path)
	if err != nil {
		return SourcePath{}, fmt.Errorf("open source archive: %w", err)
	}
	defer z.Close()
	s.Kind = "archive"
	for _, f := range z.File {
		name := filepath.ToSlash(f.Name)
		if f.FileInfo().IsDir() || shouldSkipSourcePath(name) {
			continue
		}
		s.FileCount++
		classifySourceFile(&s, name)
	}
	return s, nil
}

func shouldSkipSourcePath(path string) bool {
	path = filepath.ToSlash(path)
	parts := strings.Split(path, "/")
	for _, p := range parts {
		switch p {
		case ".git", ".gradle", "build", "node_modules", "Pods", "DerivedData", ".idea":
			return true
		}
	}
	return false
}

func classifySourceFile(s *SourcePath, path string) {
	lower := strings.ToLower(filepath.ToSlash(path))
	if strings.Contains(lower, "/android/") || strings.HasSuffix(lower, ".kt") || strings.HasSuffix(lower, ".java") || strings.HasSuffix(lower, "build.gradle") || strings.HasSuffix(lower, "build.gradle.kts") {
		s.AndroidFiles++
	}
	if strings.Contains(lower, "/ios/") || strings.HasSuffix(lower, ".swift") || strings.HasSuffix(lower, ".m") || strings.HasSuffix(lower, ".mm") || strings.HasSuffix(lower, ".pbxproj") {
		s.IOSFiles++
	}
	if strings.Contains(lower, "/api/") || strings.Contains(lower, "network") || strings.Contains(lower, "service") || strings.HasSuffix(lower, "openapi.json") || strings.HasSuffix(lower, "swagger.json") || strings.HasSuffix(lower, ".proto") {
		s.APIHints++
	}
}
