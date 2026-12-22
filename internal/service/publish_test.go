package service_test

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maxgfr/feelc/internal/project"
	"github.com/maxgfr/feelc/internal/registry"
	"github.com/maxgfr/feelc/internal/service"
)

func editable(t *testing.T, files map[string]string, open string) (*service.Server, *project.Workspace) {
	t.Helper()
	dir := t.TempDir()
	for name, src := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ws, err := project.OpenWorkspace(filepath.Join(dir, open), false)
	if err != nil {
		t.Fatal(err)
	}
	srv := service.New(registry.New(), nil, nil)
	srv.SetWorkspace(ws)
	srv.PublishProject(ws.Current())
	return srv, ws
}

const ageModel = "model \"a\" {}\ninput age : number\ndecision adult : boolean = age >= "

func body(srv *service.Server, method, path, in string) (int, string) {
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, localRequest(method, path, strings.NewReader(in)))
	return rec.Code, rec.Body.String()
}

// Two edits can reach PublishProject in the other order than they were written: what is served must be
// what is on disk.
func TestPublishKeepsTheLatestEdit(t *testing.T) {
	srv, ws := editable(t, map[string]string{"a.rules": ageModel + "18\n"}, "")
	first, err := ws.PutModule("a", ageModel+"20\n")
	if err != nil {
		t.Fatal(err)
	}
	second, err := ws.PutModule("a", ageModel+"30\n")
	if err != nil {
		t.Fatal(err)
	}
	srv.PublishProject(second)
	srv.PublishProject(first)
	if _, got := body(srv, "GET", "/v1/modules/a/source", ""); !strings.Contains(got, ">= 30") {
		t.Errorf("served source is not the last one written: %q", got)
	}
	if _, got := body(srv, "POST", "/v1/decisions/adult", `{"age": 25}`); !strings.Contains(got, `"output":false`) {
		t.Errorf("decision from the older edit: %s", got)
	}
}

// A comment does not change the hash, but GET /v1/source must show it.
func TestSourceFollowsACommentEdit(t *testing.T) {
	srv, _ := editable(t, map[string]string{"a.rules": ageModel + "18\n"}, "")
	if code, got := body(srv, "PUT", "/v1/modules/a/source", ageModel+"18 # legal age\n"); code != 200 {
		t.Fatalf("PUT: %d %s", code, got)
	}
	if _, got := body(srv, "GET", "/v1/source", ""); !strings.Contains(got, "# legal age") {
		t.Errorf("stale source: %q", got)
	}
}

// `serve --project <file.rules> --allow-edit` is documented: the file can be edited, not joined by others.
func TestEditSingleFileProject(t *testing.T) {
	srv, ws := editable(t, map[string]string{"a.rules": ageModel + "18\n"}, "a.rules")
	if code, got := body(srv, "PUT", "/v1/modules/a/source", ageModel+"21\n"); code != 200 {
		t.Fatalf("PUT: %d %s", code, got)
	}
	if src := string(ws.Current().Modules[0].Source); !strings.Contains(src, ">= 21") {
		t.Errorf("not reloaded: %q", src)
	}
	if code, got := body(srv, "POST", "/v1/modules", `{"name":"b","source":"model \"b\" {}\ndecision x : number = 1\n"}`); code != 422 || !strings.Contains(got, "serve its directory") {
		t.Errorf("create in a single-file project: %d %s", code, got)
	}
}
