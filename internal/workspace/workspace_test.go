package workspace

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestIncrementalSyncAndArtifacts(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	for _, dir := range []string{src, dst} {
		if err := os.MkdirAll(filepath.Join(dir, "代码"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(dir, name, data string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0755); err != nil {
			t.Fatal(err)
		}
	}
	write(src, "代码/run", "\x00\x01a")
	write(dst, "代码/run", "\x00\x01b")
	write(src, ".env", "私密")
	write(dst, "test.log", "保留日志")
	files, err := Manifest(src, []string{".env"})
	if err != nil || len(files) != 1 {
		t.Fatal(files, err)
	}
	diff, err := Compare(dst, files)
	if err != nil || len(diff.Changed) != 1 {
		t.Fatal(diff, err)
	}
	var stream bytes.Buffer
	if err = Pack(&stream, src, diff.Changed); err != nil {
		t.Fatal(err)
	}
	report, err := Apply(dst, &stream, nil)
	if err != nil || report.Bytes != 3 {
		t.Fatal(report, err)
	}
	diff, err = Compare(dst, files)
	if err != nil || diff.Unchanged != 1 || len(diff.Changed) != 0 {
		t.Fatal(diff, err)
	}
	stream.Reset()
	if err = Collect(&stream, dst, []string{"代码", "test.log"}, ""); err != nil {
		t.Fatal(err)
	}
	z, err := zip.NewReader(bytes.NewReader(stream.Bytes()), int64(stream.Len()))
	if err != nil || len(z.File) != 2 {
		t.Fatal(z, err)
	}
}
func TestSyncRejectsEscapesAndInterruptedTar(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "app"), []byte("旧版本"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"app", "../other", "/absolute", "C:\\outside"} {
		var buf bytes.Buffer
		tw := tar.NewWriter(&buf)
		if err := tw.WriteHeader(&tar.Header{Name: name, Size: 10, Mode: 0644}); err != nil {
			t.Fatal(err)
		}
		_, _ = tw.Write([]byte("abc"))
		if name != "app" {
			_, _ = tw.Write([]byte("defghij"))
			_ = tw.Close()
		}
		if _, err := Apply(dir, &buf, nil); err == nil {
			t.Fatal("不应写入", name)
		}
	}
	if b, err := os.ReadFile(filepath.Join(dir, "app")); err != nil || string(b) != "旧版本" {
		t.Fatal("中断后覆盖了旧版本")
	}
}
