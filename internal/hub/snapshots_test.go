package hub

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
)

func TestColdCloneAndRestore(t *testing.T) {
	ctx := t.Context()
	d := &demoEngine{samples: map[string]Sample{}}
	path := filepath.Join(t.TempDir(), "environment.db")
	h := testPool(t, d, path)
	h.demo = true
	task := envForTest("保存现场")
	task.Project = "demo"
	e, err := h.Acquire(task, "Web")
	if err != nil {
		t.Fatal(err)
	}
	h.jobs.Wait()
	source := d.nodes[0].ID
	in := snapshotInput{Environment: e.ID, Name: "部署完成"}
	if _, err = h.takeSnapshot(ctx, in); err == nil {
		t.Fatal("不允许对运行中的机器保存冷快照")
	}
	if _, err = h.Modify(e.ID, "stop", "Web", nil); err != nil {
		t.Fatal(err)
	}
	h.jobs.Wait()
	s, err := h.takeSnapshot(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	h.jobs.Wait()
	if err = h.Close(); err != nil {
		t.Fatal(err)
	}
	h = testPool(t, d, path)
	h.demo = true
	request := Create{Name: "复现副本", Snapshot: s.ID, TaskID: "repro-20"}
	clone, err := h.Acquire(request, "MCP")
	if err != nil {
		t.Fatal(err)
	}
	h.jobs.Wait()
	clone, _ = h.get(clone.ID)
	if clone.Phase != "active" || clone.ID == e.ID || clone.Machines[0].ID == source {
		t.Fatalf("克隆未隔离 %+v", clone)
	}
	repeated, err := h.Acquire(request, "MCP")
	if err != nil || repeated.ID != clone.ID || repeated.Project != task.Project {
		t.Fatalf("未按快照原项目复用副本，%+v，%v", repeated, err)
	}
	if err = h.dropSnapshot(ctx, s.ID); err == nil {
		t.Fatal("删除了克隆依赖的快照")
	}
	if _, err = h.restore(ctx, s.ID); err != nil {
		t.Fatal(err)
	}
	h.jobs.Wait()
	restored, err := h.get(e.ID)
	if err != nil || restored.Phase != "active" || restored.Machines[0].ID == source || len(d.nodes) != 2 {
		t.Fatalf("原环境恢复失败 %+v，%v", restored, err)
	}
	for _, id := range []string{clone.ID, e.ID} {
		if _, err = h.Modify(id, "release", "Web", nil); err != nil {
			t.Fatal(err)
		}
		h.jobs.Wait()
	}
	if err = h.dropSnapshot(ctx, s.ID); err != nil {
		t.Fatal(err)
	}
}

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func response(body string) *http.Response {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}
}
func TestContainerCheckpointVolume(t *testing.T) {
	const blob = "来自匿名数据卷的内容"
	restored := ""
	d := &Docker{images: t.TempDir(), client: &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		if r.Body != nil {
			defer r.Body.Close()
		}
		switch r.URL.Path {
		case "/v1.44/containers/a/json":
			return response(`{"Id":"a","Config":{"Labels":{"devhub.environment":"env-foo","devhub.role":"db"}},"Mounts":[{"Type":"volume","Destination":"/db"}]}`), nil
		case "/v1.44/containers/a/archive":
			if r.URL.Query().Get("path") != "/db/." {
				t.Error(r.URL)
			}
			return response(blob), nil
		case "/v1.44/commit", "/v1.44/images/devhub-snapshot:snap-123456abcdef-db/json":
			return response(`{"Id":"sha256:saved"}`), nil
		case "/v1.44/containers/create":
			var cfg struct {
				Image  string
				Labels map[string]string
			}
			_ = json.NewDecoder(r.Body).Decode(&cfg)
			if cfg.Image != "sha256:saved" || cfg.Labels[envLabel] != "env-clone" {
				t.Errorf("没有使用保存的镜像或副本的标签 %+v", cfg)
			}
			return response(`{"Id":"b"}`), nil
		case "/v1.44/containers/b/archive":
			if r.URL.Query().Get("path") != "/db" {
				t.Error(r.URL)
			}
			b, _ := io.ReadAll(r.Body)
			restored = string(b)
			return response(""), nil
		default:
			t.Error(r.URL)
			return nil, errors.New("意外请求")
		}
	})}}
	in := nodeRequest{Spec: Spec{Role: "db", Kind: "container", Image: "redis", Native: true}, ID: "a", Env: "env-foo", Checkpoint: Checkpoint{Key: "snap-123456abcdef-db"}}
	item, err := d.checkpoint(t.Context(), "capture", in)
	if err != nil {
		t.Fatal(err)
	}
	in.Checkpoint, in.Env = item, "env-clone"
	result, err := d.checkpoint(t.Context(), "restore", in)
	if err != nil || result.Image != "b" || restored != blob {
		t.Fatalf("未正确恢复匿名卷 %s，%v", restored, err)
	}
}

func TestSavedLayersRequireSnapshotPermission(t *testing.T) {
	d := &Docker{client: &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		if !strings.HasSuffix(r.URL.Path, "/json") {
			t.Fatal("不应创建新容器")
		}
		return response(`{"RepoTags":["devhub-snapshot:snap-123456abcdef-db","duplicate:local"]}`), nil
	})}}
	if _, err := d.Create(t.Context(), "env-unrelated", Spec{Image: "duplicate:local", Role: "db", Kind: "container"}); err == nil || !strings.Contains(err.Error(), "快照") {
		t.Fatal("普通容器创建没有限制对快照数据的引用", err)
	}
}
