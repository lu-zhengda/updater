package scripts

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestWorkflowTriggers(t *testing.T) {
	files, err := os.ReadDir("../.github/workflows")
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		name := file.Name()
		if !strings.HasSuffix(name, ".yml") && !strings.HasSuffix(name, ".yaml") {
			continue
		}
		data, err := os.ReadFile(filepath.Join("../.github/workflows", name))
		if err != nil {
			t.Fatal(err)
		}
		var workflow struct {
			On          any
			Concurrency yaml.Node
		}
		if err := yaml.Unmarshal(data, &workflow); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		blocked := "pull_request_target"
		switch events := workflow.On.(type) {
		case string:
			if events == blocked {
				t.Errorf("%s: GitHub policy blocks %s", name, blocked)
			}
		case []any:
			for _, event := range events {
				if event == blocked {
					t.Errorf("%s: GitHub policy blocks %s", name, blocked)
				}
			}
		case map[string]any:
			if _, ok := events[blocked]; ok {
				t.Errorf("%s: GitHub policy blocks %s", name, blocked)
			}
		}
		switch name {
		case "release.yml", "release-on-merge.yml", "dependabot-label.yml":
			var concurrency struct{ Queue string }
			if err := workflow.Concurrency.Decode(&concurrency); err != nil || concurrency.Queue != "max" {
				t.Errorf("%s: expected queue: max", name)
			}
		}
	}
}
