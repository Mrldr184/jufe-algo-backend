package filefmt

import (
	"archive/zip"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const zipDateLayout = "20060102"

// ZipEntry 是 ZIP 内的一个单人文件；Write 由调用方流式写入，避免整包驻留内存。
type ZipEntry struct {
	Name  string
	Write func(io.Writer) error
}

// ZipName 生成「<班级名或队名>-历史做题记录-YYYYMMDD.zip」；scope 做同样的文件名清洗，
// 主体截断到 80 字符，at 由调用方注入（不在包内取当前时间）。
func ZipName(scopeName string, at time.Time) string {
	scope := truncateRunes(cleanFilename(strings.TrimSpace(scopeName)), maxFilenameRunes)
	if scope == "" {
		scope = "导出"
	}
	return scope + "-历史做题记录-" + at.Format(zipDateLayout) + ".zip"
}

// WriteZipAtomic 在 dir 下写 <zipName>.tmp-<rand>，fsync + close 后 rename 为目标文件。
// 目标文件权限为 perm（0 表示 0600）；ZIP 内只有 entries 对应的单人文件，重名自动追加
// -2/-3 后缀。返回最终路径与字节数。
func WriteZipAtomic(dir, zipName string, entries []ZipEntry, perm os.FileMode) (string, int64, error) {
	if perm == 0 {
		perm = 0o600
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", 0, err
	}
	target := filepath.Join(dir, cleanZipBase(zipName))
	tmp, err := os.CreateTemp(dir, filepath.Base(target)+".tmp-*")
	if err != nil {
		return "", 0, err
	}
	tmpPath := tmp.Name()
	if err = tmp.Chmod(perm); err != nil {
		return "", 0, closeAndRemove(tmp, tmpPath, err)
	}
	zw := zip.NewWriter(tmp)
	if err = writeZipEntries(zw, entries, perm); err != nil {
		_ = zw.Close()
		return "", 0, closeAndRemove(tmp, tmpPath, err)
	}
	if err = zw.Close(); err != nil {
		return "", 0, closeAndRemove(tmp, tmpPath, err)
	}
	if err = tmp.Sync(); err != nil {
		return "", 0, closeAndRemove(tmp, tmpPath, err)
	}
	if err = tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", 0, err
	}
	if err = os.Rename(tmpPath, target); err != nil {
		_ = os.Remove(tmpPath)
		return "", 0, err
	}
	info, err := os.Stat(target)
	if err != nil {
		return "", 0, err
	}
	return target, info.Size(), nil
}

func closeAndRemove(file *os.File, path string, cause error) error {
	_ = file.Close()
	_ = os.Remove(path)
	return cause
}

func writeZipEntries(zw *zip.Writer, entries []ZipEntry, perm os.FileMode) error {
	used := make(map[string]struct{}, len(entries))
	for i := range entries {
		entryHeader := &zip.FileHeader{
			Name:   uniqueEntryName(used, cleanEntryName(entries[i].Name)),
			Method: zip.Deflate,
		}
		entryHeader.SetMode(perm)
		dst, err := zw.CreateHeader(entryHeader)
		if err != nil {
			return err
		}
		if entries[i].Write == nil {
			continue
		}
		if err := entries[i].Write(dst); err != nil {
			return err
		}
	}
	return nil
}

func cleanZipBase(zipName string) string {
	name := cleanFilename(filepath.Base(strings.TrimSpace(zipName)))
	if name == "" || name == "." || name == ".." {
		return "export.zip"
	}
	return name
}

func cleanEntryName(raw string) string {
	name := cleanFilename(filepath.Base(strings.TrimSpace(raw)))
	if name == "" || name == "." || name == ".." {
		return "export"
	}
	return name
}

func uniqueEntryName(used map[string]struct{}, name string) string {
	candidate := name
	for n := 2; ; n++ {
		if _, exists := used[candidate]; !exists {
			used[candidate] = struct{}{}
			return candidate
		}
		candidate = numberedName(name, n)
	}
}

func numberedName(name string, n int) string {
	ext := filepath.Ext(name)
	return strings.TrimSuffix(name, ext) + "-" + strconv.Itoa(n) + ext
}
