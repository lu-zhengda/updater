package scripts

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// Pages deploys the uploaded site. Only diagnostic uploads may fail.
func TestWorkflowArtifactPolicy(t *testing.T) {
	type steps struct {
		Steps []struct {
			Uses     string
			Run      string
			Continue any `yaml:"continue-on-error"`
			With     map[string]string
		}
	}
	err := filepath.WalkDir("../.github", func(path string, file fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := file.Name()
		if file.IsDir() || (filepath.Ext(name) != ".yml" && filepath.Ext(name) != ".yaml") {
			return nil
		}
		if filepath.Dir(path) != "../.github/workflows" && name != "action.yml" && name != "action.yaml" {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var doc struct {
			Jobs map[string]steps
			Runs steps
		}
		if err := yaml.Unmarshal(data, &doc); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		if doc.Jobs == nil {
			doc.Jobs = map[string]steps{"composite": doc.Runs}
		}
		for job, config := range doc.Jobs {
			for i, step := range config.Steps {
				action, _, _ := strings.Cut(strings.ToLower(step.Uses), "@")
				_, repo, _ := strings.Cut(action, "/")
				repo, _, _ = strings.Cut(repo, "/")
				if repo == "download-artifact" || strings.Contains(step.Run, "gh run download") {
					t.Errorf("%s job %s step %d: define a fatal upload policy for this handoff", path, job, i+1)
				}
				if repo == "upload-pages-artifact" {
					if name != "site.yml" || job != "check" || step.Continue != nil || step.With["path"] != "site/public" || step.With["retention-days"] != "1" {
						t.Errorf("%s job %s step %d: Pages requires a fatal, one-day site upload", path, job, i+1)
					}
				}
				if repo == "upload-artifact" {
					days := step.With["retention-days"]
					if len(days) != 1 || days < "1" || days > "7" || step.Continue != true {
						t.Errorf("%s job %s step %d: diagnostic uploads require retention-days 1–7 and continue-on-error: true", path, job, i+1)
					}
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
