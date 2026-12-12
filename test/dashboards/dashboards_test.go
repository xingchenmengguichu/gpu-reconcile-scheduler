// Package dashboards validates the Grafana dashboard JSON that ships with the
// deployment skeletons.
package dashboards

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

type panel struct {
	ID          int    `json:"id"`
	Type        string `json:"type"`
	Title       string `json:"title"`
	Description string `json:"description"`
	GridPos     struct {
		H int `json:"h"`
		W int `json:"w"`
		X int `json:"x"`
		Y int `json:"y"`
	} `json:"gridPos"`
}

type variable struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

type link struct {
	Type string   `json:"type"`
	Tags []string `json:"tags"`
}

type dashboard struct {
	Title       string  `json:"title"`
	UID         string  `json:"uid"`
	Description string  `json:"description"`
	Panels      []panel `json:"panels"`
	Templating  struct {
		List []variable `json:"list"`
	} `json:"templating"`
	Links []link `json:"links"`
}

func TestDashboards(t *testing.T) {
	paths, err := filepath.Glob(filepath.Join("..", "..", "deploy", "dashboards", "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) != 3 {
		t.Fatalf("dashboard count = %d, want 3", len(paths))
	}

	uids := make(map[string]bool)
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var d dashboard
		if err := json.Unmarshal(data, &d); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		if d.Title == "" || d.UID == "" || d.Description == "" {
			t.Fatalf("%s: missing title, uid, or description", path)
		}
		if uids[d.UID] {
			t.Fatalf("%s: duplicate uid %q", path, d.UID)
		}
		uids[d.UID] = true

		ids := make(map[int]bool)
		hasDatasource := false
		for _, v := range d.Templating.List {
			if v.Type == "datasource" {
				hasDatasource = true
			}
		}
		if !hasDatasource {
			t.Fatalf("%s: no datasource variable", path)
		}

		for _, p := range d.Panels {
			if ids[p.ID] {
				t.Fatalf("%s: duplicate panel id %d", path, p.ID)
			}
			ids[p.ID] = true
			if p.GridPos.W <= 0 || p.GridPos.H <= 0 || p.GridPos.X+p.GridPos.W > 24 {
				t.Fatalf("%s: panel %q has invalid grid %+v", path, p.Title, p.GridPos)
			}
			if p.Type != "row" && p.Type != "text" && p.Description == "" {
				t.Fatalf("%s: panel %q has no description", path, p.Title)
			}
		}

		hasDropdown := false
		for _, l := range d.Links {
			if l.Type == "dashboards" && len(l.Tags) > 0 {
				hasDropdown = true
			}
		}
		if !hasDropdown {
			t.Fatalf("%s: no dashboard dropdown link", path)
		}
	}
}
