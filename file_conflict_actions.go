package main

import (
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/pmezard/go-difflib/difflib"
)

const (
	maxConflictTextBytes = 512 * 1024
	maxConflictLines     = 4000
)

var errConflictFileUnavailable = errors.New("파일을 열 수 없습니다. 충돌 목록과 파일 위치를 확인하세요")

type ConflictPreview struct {
	Mode string
	Text string
}

type ConflictComparison struct {
	Mode  string
	Hunks [][]ConflictDiffLine
}

type ConflictDiffLine struct {
	OriginalLine int
	CopyLine     int
	Kind         string
	Text         string
}

func (d *Desktop) OpenConflictFile(id, path string, external bool) (ConflictPreview, error) {
	content, resolved, err := d.readConflictFile(id, path)
	if err != nil {
		return ConflictPreview{}, err
	}
	if content.Mode == "text" && !external {
		return content, nil
	}
	// Use the OS association for document types. Other files can be selected
	// in the file manager, so clicking a synced program never launches it.
	switch strings.ToLower(filepath.Ext(resolved)) {
	case ".txt", ".md", ".log", ".csv", ".tsv", ".json", ".gd", ".tscn", ".tres", ".godot",
		".rtf", ".pdf", ".docx", ".xlsx", ".pptx",
		".odt", ".ods", ".odp", ".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp", ".tif", ".tiff",
		".mp3", ".wav", ".ogg", ".flac", ".m4a", ".mp4", ".mov", ".mkv", ".webm", ".blend", ".psd":
		err = d.native.Browser.OpenFile(resolved)
		if err == nil {
			return ConflictPreview{}, nil
		}
	}
	return ConflictPreview{}, d.native.Env.OpenFileManager(resolved, true)
}

func (d *Desktop) CompareConflictFiles(id, original, copyPath string) (ConflictComparison, error) {
	d.mu.Lock()
	conflicts := d.fileConflicts[id]
	d.mu.Unlock()
	found := slices.ContainsFunc(conflicts, func(conflict FileConflict) bool {
		return conflict.Original == original && slices.Contains(conflict.Copies, copyPath)
	})
	if !found {
		return ConflictComparison{}, errConflictFileUnavailable
	}
	left, _, err := d.readConflictFile(id, original)
	if err != nil {
		return ConflictComparison{}, err
	}
	right, _, err := d.readConflictFile(id, copyPath)
	if err != nil {
		return ConflictComparison{}, err
	}
	if left.Mode == "large" || right.Mode == "large" {
		return ConflictComparison{Mode: "large"}, nil
	}
	if left.Mode != "text" || right.Mode != "text" {
		return ConflictComparison{Mode: "binary"}, nil
	}
	return compareConflictText(left.Text, right.Text), nil
}

func (d *Desktop) readConflictFile(id, path string) (ConflictPreview, string, error) {
	d.mu.Lock()
	conflicts := d.fileConflicts[id]
	d.mu.Unlock()
	allowed := slices.ContainsFunc(conflicts, func(conflict FileConflict) bool {
		return conflict.Original == path || slices.Contains(conflict.Copies, path)
	})
	if !allowed {
		return ConflictPreview{}, "", errConflictFileUnavailable
	}
	entry, err := d.registry().readEntry(id)
	if err != nil {
		return ConflictPreview{}, "", errConflictFileUnavailable
	}
	for _, folder := range entry.Project.Folders {
		if !filepath.IsAbs(folder.Path) || !isInside(folder.Path, path) {
			continue
		}
		relative, err := filepath.Rel(folder.Path, path)
		if err != nil {
			return ConflictPreview{}, "", errConflictFileUnavailable
		}
		return readSharedConflictFile(folder.Path, relative)
	}
	return ConflictPreview{}, "", errConflictFileUnavailable
}

func readSharedConflictFile(folder, relative string) (ConflictPreview, string, error) {
	resolvedFolder, err := filepath.EvalSymlinks(folder)
	if err != nil {
		return ConflictPreview{}, "", errConflictFileUnavailable
	}
	resolved, err := filepath.EvalSymlinks(filepath.Join(resolvedFolder, relative))
	if err != nil || !isInside(resolvedFolder, resolved) {
		return ConflictPreview{}, "", errConflictFileUnavailable
	}
	root, err := os.OpenRoot(resolvedFolder)
	if err != nil {
		return ConflictPreview{}, "", errConflictFileUnavailable
	}
	defer root.Close()
	relative, err = filepath.Rel(resolvedFolder, resolved)
	if err != nil {
		return ConflictPreview{}, "", errConflictFileUnavailable
	}
	info, err := root.Lstat(relative)
	if err != nil || !info.Mode().IsRegular() {
		return ConflictPreview{}, "", errConflictFileUnavailable
	}
	if info.Size() > maxConflictTextBytes {
		return ConflictPreview{Mode: "large"}, resolved, nil
	}
	file, err := root.Open(relative)
	if err != nil {
		return ConflictPreview{}, "", errConflictFileUnavailable
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxConflictTextBytes+1))
	if err != nil {
		return ConflictPreview{}, "", errConflictFileUnavailable
	}
	if len(data) > maxConflictTextBytes {
		return ConflictPreview{Mode: "large"}, resolved, nil
	}
	value, ok := decodeConflictText(data)
	if !ok {
		return ConflictPreview{Mode: "binary"}, resolved, nil
	}
	return ConflictPreview{Mode: "text", Text: value}, resolved, nil
}

func decodeConflictText(data []byte) (string, bool) {
	if len(data) >= 2 {
		var order binary.ByteOrder
		switch string(data[:2]) {
		case "\xff\xfe":
			order = binary.LittleEndian
		case "\xfe\xff":
			order = binary.BigEndian
		}
		if order != nil {
			data = data[2:]
			if len(data)%2 != 0 {
				return "", false
			}
			units := make([]uint16, len(data)/2)
			for index := range units {
				units[index] = order.Uint16(data[2*index:])
			}
			data = []byte(string(utf16.Decode(units)))
		}
	}
	if !utf8.Valid(data) || slices.Contains(data, 0) {
		return "", false
	}
	return strings.TrimPrefix(string(data), "\ufeff"), true
}

func compareConflictText(original, copyText string) ConflictComparison {
	// Match the displayed lines across Windows and Unix line endings.
	left := strings.Split(strings.ReplaceAll(original, "\r\n", "\n"), "\n")
	right := strings.Split(strings.ReplaceAll(copyText, "\r\n", "\n"), "\n")
	if slices.Equal(left, right) {
		return ConflictComparison{Mode: "same"}
	}
	if len(left) > maxConflictLines || len(right) > maxConflictLines {
		return ConflictComparison{Mode: "large"}
	}
	comparison := ConflictComparison{Mode: "diff"}
	matcher := difflib.NewMatcher(left, right)
	for _, group := range matcher.GetGroupedOpCodes(3) {
		var lines []ConflictDiffLine
		for _, op := range group {
			if op.Tag == 'e' {
				for i := op.I1; i < op.I2; i++ {
					lines = append(lines, ConflictDiffLine{i + 1, op.J1 + i - op.I1 + 1, "context", left[i]})
				}
				continue
			}
			for i := op.I1; i < op.I2; i++ {
				lines = append(lines, ConflictDiffLine{i + 1, 0, "original", left[i]})
			}
			for j := op.J1; j < op.J2; j++ {
				lines = append(lines, ConflictDiffLine{0, j + 1, "copy", right[j]})
			}
		}
		comparison.Hunks = append(comparison.Hunks, lines)
	}
	return comparison
}
