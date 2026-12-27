// Package workspace 为本地命令行和来宾 Worker 提供相同的文件清单和路径规则。
package workspace

import (
	"archive/tar"
	"archive/zip"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

type Entry struct {
	Path       string    `json:"path"`
	Size       int64     `json:"size,omitzero"`
	SHA256     string    `json:"sha256,omitempty"`
	Executable bool      `json:"executable,omitzero"`
	Directory  bool      `json:"directory,omitzero"`
	Modified   time.Time `json:"modified,omitzero"`
}
type Change struct {
	Path       string `json:"path"`
	Text       string `json:"text,omitempty"`
	Base64     string `json:"base64,omitempty"`
	Executable bool   `json:"executable,omitzero"`
}

type Diff struct {
	Changed   []string `json:"changed"`
	Unchanged int      `json:"unchanged"`
}
type Report struct {
	Written []string `json:"written"`
	Bytes   int64    `json:"bytes"`
}

func local(name string) (string, error) {
	if strings.Contains(name, "\\") || name == "." {
		return "", fmt.Errorf("无效的相对路径 %q", name)
	}
	return filepath.Localize(name)
}

func digest(f *os.File) (string, error) {
	defer f.Close()
	sum := sha256.New()
	if _, err := io.Copy(sum, f); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sum.Sum(nil)), nil
}

// 只同步普通文件，不跟随项目中的链接。排除模式对相对路径及文件名生效。
func Manifest(dir string, exclude []string) ([]Entry, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	items := []Entry{}
	err = fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if name == "." {
			return nil
		}
		for _, pattern := range exclude {
			matched, err := path.Match(pattern, name)
			if err != nil {
				return err
			}
			byName, _ := path.Match(pattern, d.Name())
			if matched || byName {
				if d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
		}
		if !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		fn, err := local(name)
		if err != nil {
			return err
		}
		f, err := root.Open(fn)
		if err != nil {
			return err
		}
		hash, err := digest(f)
		if err != nil {
			return err
		}
		items = append(items, Entry{Path: name, Size: info.Size(), SHA256: hash, Executable: info.Mode()&0111 != 0})
		return nil
	})
	return items, err
}

func List(dir string) ([]Entry, error) {
	names, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	entries := []Entry{}
	for _, d := range names {
		info, err := d.Info()
		if err != nil {
			return nil, err
		}
		entries = append(entries, Entry{Path: d.Name(), Size: info.Size(), Directory: d.IsDir(), Executable: info.Mode()&0111 != 0, Modified: info.ModTime()})
	}
	return entries, nil
}

func Compare(dir string, files []Entry) (Diff, error) {
	diff := Diff{Changed: []string{}}
	root, err := os.OpenRoot(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return diff, err
	}
	if root != nil {
		defer root.Close()
	}
	for _, item := range files {
		name, err := local(item.Path)
		if err != nil {
			return diff, err
		}
		match := false
		if root != nil {
			info, err := root.Stat(name)
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return diff, err
			}
			if err == nil && info.Mode().IsRegular() && info.Size() == item.Size && (runtime.GOOS == "windows" || (info.Mode()&0111 != 0) == item.Executable) {
				f, err := root.Open(name)
				if err != nil {
					return diff, err
				}
				hash, err := digest(f)
				if err != nil {
					return diff, err
				}
				match = hash == item.SHA256
			}
		}
		if match {
			diff.Unchanged++
		} else {
			diff.Changed = append(diff.Changed, item.Path)
		}
	}
	return diff, nil
}

func Pack(w io.Writer, dir string, paths []string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	tw := tar.NewWriter(w)
	for _, p := range paths {
		fn, err := local(p)
		if err != nil {
			return err
		}
		info, err := root.Lstat(fn)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("%s 不是普通文件", p)
		}
		header, err := tar.FileInfoHeader(info, "")
		if err != nil {
			return err
		}
		header.Name = p
		if err = tw.WriteHeader(header); err != nil {
			return err
		}
		f, err := root.Open(fn)
		if err != nil {
			return err
		}
		_, err = io.Copy(tw, f)
		if err = errors.Join(err, f.Close()); err != nil {
			return err
		}
	}
	return tw.Close()
}

// 接收完成后才替换目标文件，网络中断不会留下半个可执行程序。
func write(root *os.Root, rel string, exec bool, src io.Reader, report *Report) error {
	dst, err := local(rel)
	if err != nil {
		return err
	}
	if err = root.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		return err
	}
	mode := os.FileMode(0644)
	if exec {
		mode = 0755
	}
	temp := filepath.Join(filepath.Dir(dst), ".sync-"+rand.Text())
	f, err := root.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	defer root.Remove(temp)
	size, err := io.Copy(f, src)
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if err = root.Rename(temp, dst); err != nil {
		return err
	}
	report.Written = append(report.Written, rel)
	report.Bytes += size
	return nil
}
func Apply(dir string, stream io.Reader, changes []Change) (Report, error) {
	result := Report{Written: []string{}}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return result, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return result, err
	}
	defer root.Close()
	if stream != nil {
		reader := tar.NewReader(stream)
		for {
			hdr, err := reader.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				return result, err
			}
			if hdr.Typeflag != tar.TypeReg {
				return result, errors.New("项目同步仅支持普通文件")
			}
			if err = write(root, hdr.Name, hdr.Mode&0111 != 0, reader, &result); err != nil {
				return result, err
			}
		}
		return result, nil
	}
	for _, change := range changes {
		var src io.Reader = strings.NewReader(change.Text)
		if change.Base64 != "" {
			if change.Text != "" {
				return result, errors.New("请在文本和 Base64 之间选择一种")
			}
			src = base64.NewDecoder(base64.StdEncoding, strings.NewReader(change.Base64))
		}
		if err = write(root, change.Path, change.Executable, src, &result); err != nil {
			return result, err
		}
	}
	return result, nil
}

// Collect 按相对路径收集文件或目录，ZIP 数据直接写入输出流。
func Collect(w io.Writer, dir string, paths []string, skip string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	if len(paths) == 0 {
		paths = []string{"."}
	}
	zw := zip.NewWriter(w)
	seen := map[string]bool{}
	for _, start := range paths {
		if !fs.ValidPath(start) || strings.Contains(start, "\\") {
			return errors.New("请使用相对路径收集产物")
		}
		err = fs.WalkDir(root.FS(), start, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !d.Type().IsRegular() || seen[p] {
				return nil
			}
			name, err := local(p)
			if err != nil {
				return err
			}
			abs, _ := filepath.Abs(filepath.Join(dir, name))
			if skip != "" && abs == skip {
				return nil
			}
			seen[p] = true
			info, err := d.Info()
			if err != nil {
				return err
			}
			header, err := zip.FileInfoHeader(info)
			if err != nil {
				return err
			}
			header.Name = p
			header.Method = zip.Deflate
			if slices.Contains([]string{".png", ".zip", ".gz", ".mp4", ".exe"}, strings.ToLower(path.Ext(p))) {
				header.Method = zip.Store
			}
			dst, err := zw.CreateHeader(header)
			if err != nil {
				return err
			}
			f, err := root.Open(name)
			if err != nil {
				return err
			}
			_, err = io.Copy(dst, f)
			return errors.Join(err, f.Close())
		})
		if err != nil {
			return err
		}
	}
	return zw.Close()
}
