package gcp

import (
	"reflect"
	"strings"
	"testing"

	"github.com/Enforc3rr/agentctl/internal/module"
)

func TestEditAddRemove(t *testing.T) {
	g := &GCP{}
	spec := map[string]any{"project": "p", "roles": []any{"roles/storage.objectViewer"}}
	got, err := g.AddPermissions(spec, []string{"roles/bigquery.dataViewer", "roles/storage.objectViewer"})
	if err != nil {
		t.Fatal(err)
	}
	if r := module.StrList(got, "roles"); !reflect.DeepEqual(r, []string{"roles/storage.objectViewer", "roles/bigquery.dataViewer"}) {
		t.Fatalf("roles = %v", r)
	}
	if got["project"] != "p" || len(module.StrList(spec, "roles")) != 1 {
		t.Fatalf("input mutated: %v", spec)
	}
	got, err = g.RemovePermissions(got, []string{"roles/storage.objectViewer"})
	if err != nil || !reflect.DeepEqual(module.StrList(got, "roles"), []string{"roles/bigquery.dataViewer"}) {
		t.Fatalf("remove = %v, %v", got, err)
	}
	if _, err := g.RemovePermissions(got, []string{"roles/owner"}); err == nil || !strings.Contains(err.Error(), "roles/owner is not in this role") {
		t.Fatalf("remove absent: %v", err)
	}
}
