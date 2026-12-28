package scripts

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// All current uploads are diagnostics. Require an explicit policy change for
// the first artifact handoff so its producer stays fatal.
func TestWorkflowArtifactPolicy(t *testing.T) {
	const workflows = "../.github/workflows"
	files, err := os.ReadDir(workflows)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		name := file.Name()
		if !strings.HasSuffix(name, ".yml") && !strings.HasSuffix(name, ".yaml") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(workflows, name))
		if err != nil {
			t.Fatal(err)
		}
		var workflow struct {
			Jobs map[string]struct {
				Steps []struct {
					Uses     string
					Continue any `yaml:"continue-on-error"`
					With     map[string]string
				}
			}
		}
		if err := yaml.Unmarshal(data, &workflow); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for job, config := range workflow.Jobs {
			for i, step := range config.Steps {
				action, _, _ := strings.Cut(strings.ToLower(step.Uses), "@")
				switch action {
				case "actions/download-artifact":
					t.Errorf("%s job %s step %d: define a fatal upload policy for this handoff", name, job, i+1)
				case "actions/upload-artifact":
					days, err := strconv.Atoi(step.With["retention-days"])
					if err != nil || days < 1 || days > 7 || step.Continue != true {
						t.Errorf("%s job %s step %d: diagnostic uploads require retention-days 1–7 and continue-on-error: true", name, job, i+1)
					}
				}
			}
		}
	}
}
