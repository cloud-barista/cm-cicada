package airflow

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloud-barista/cm-cicada/lib/airflow/catalog"
	"github.com/cloud-barista/cm-cicada/lib/config"
	"github.com/cloud-barista/cm-cicada/pkg/api/rest/model"
)

func TestBuildBashTaskOptionsDisabledByDefault(t *testing.T) {
	orig := config.CMCicadaConfig.CMCicada.Security.AllowBashTask
	t.Cleanup(func() {
		config.CMCicadaConfig.CMCicada.Security.AllowBashTask = orig
	})

	typeDef := catalog.TaskTypeDef{
		ID:            "bash",
		OperatorClass: "airflow.operators.bash.BashOperator",
	}
	comp := &model.TaskComponent{
		Type: "bash",
		Spec: model.Spec{"bash_command": "echo ok"},
	}
	task := model.Task{Name: "t1"}

	config.CMCicadaConfig.CMCicada.Security.AllowBashTask = ""
	if _, err := buildBashTaskOptions(typeDef, comp, task); err == nil {
		t.Fatal("expected error when allow_bash_task is empty (default false)")
	} else if !strings.Contains(err.Error(), "CICADA_ALLOW_BASH_TASK=true") {
		t.Fatalf("unexpected error message: %v", err)
	}

	config.CMCicadaConfig.CMCicada.Security.AllowBashTask = "false"
	if _, err := buildBashTaskOptions(typeDef, comp, task); err == nil {
		t.Fatal("expected error when allow_bash_task is false")
	}

	config.CMCicadaConfig.CMCicada.Security.AllowBashTask = "true"
	opts, err := buildBashTaskOptions(typeDef, comp, task)
	if err != nil {
		t.Fatalf("expected bash task allowed when true, got error: %v", err)
	}
	if opts["bash_command"] != "echo ok" {
		t.Fatalf("unexpected bash_command: %v", opts["bash_command"])
	}
}

func TestSafeSubPath(t *testing.T) {
	base := t.TempDir()

	valid, err := safeSubPath(base, "workflow-123")
	if err != nil {
		t.Fatalf("expected valid segment to pass, got error: %v", err)
	}
	if valid != filepath.Join(filepath.Clean(base), "workflow-123") {
		t.Fatalf("unexpected path: %s", valid)
	}

	badSegments := []string{"", ".", "..", "../escape", "a/b", "a\\b", "/abs"}
	for _, seg := range badSegments {
		if _, err := safeSubPath(base, seg); err == nil {
			t.Errorf("expected safeSubPath(%q) to fail", seg)
		}
	}
}

func TestDAGWritersRejectTraversal(t *testing.T) {
	base := t.TempDir()
	origDir := config.CMCicadaConfig.CMCicada.DAGDirectoryHost
	t.Cleanup(func() {
		config.CMCicadaConfig.CMCicada.DAGDirectoryHost = origDir
	})
	config.CMCicadaConfig.CMCicada.DAGDirectoryHost = base

	wf := &model.Workflow{
		ID:          "../escape",
		WorkflowKey: "../escape",
		Name:        "traversal",
	}
	if _, err := ensureWorkflowDir(wf); err == nil {
		t.Fatal("expected ensureWorkflowDir to reject traversal workflow key")
	}

	dagDir := filepath.Join(base, "safe-dag")
	if err := os.MkdirAll(dagDir, 0o755); err != nil {
		t.Fatalf("mkdir dagDir: %v", err)
	}

	err := writeTaskGroupYAML(
		&model.Workflow{ID: "safe-dag"},
		dagDir,
		model.TaskGroup{ID: "../escape-tg", Name: "tg"},
		map[string]string{},
		map[string]struct{}{},
		map[string]struct{}{},
	)
	if err == nil {
		t.Fatal("expected writeTaskGroupYAML to reject traversal task group ID")
	}

	tgDir := filepath.Join(dagDir, "safe-tg")
	if err := os.MkdirAll(tgDir, 0o755); err != nil {
		t.Fatalf("mkdir tgDir: %v", err)
	}

	// Missing component fails earlier, so confirm traversal fails via safeSubPath directly for task filenames.
	if _, err := safeSubPath(tgDir, "../evil.yml"); err == nil {
		t.Fatal("expected safeSubPath to reject traversal task filename")
	}
}
