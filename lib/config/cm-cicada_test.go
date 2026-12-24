package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func setupValidMinimalConfig(t *testing.T) {
	t.Helper()
	tmpDir := t.TempDir()
	taskTypesPath := filepath.Join(tmpDir, "task_types.yaml")
	if err := os.WriteFile(taskTypesPath, []byte("task_types: []\n"), 0o600); err != nil {
		t.Fatalf("write task_types.yaml: %v", err)
	}

	orig := CMCicadaConfig
	t.Cleanup(func() {
		CMCicadaConfig = orig
	})

	CMCicadaConfig = cmCicadaConfig{}
	CMCicadaConfig.CMCicada.TaskComponent.LoadExamples = "false"
	CMCicadaConfig.CMCicada.WorkflowTemplate.TemplatesDirectory = tmpDir
	CMCicadaConfig.CMCicada.TaskTypesPath = taskTypesPath
	CMCicadaConfig.CMCicada.AirflowServer.Address = "127.0.0.1:8080"
	CMCicadaConfig.CMCicada.AirflowServer.UseTLS = "false"
	CMCicadaConfig.CMCicada.AirflowServer.InitRetry = "1"
	CMCicadaConfig.CMCicada.AirflowServer.Timeout = "5"
	CMCicadaConfig.CMCicada.AirflowServer.Username = "airflow"
	CMCicadaConfig.CMCicada.AirflowServer.Password = "airflow-pass"
	CMCicadaConfig.CMCicada.DAGDirectoryHost = tmpDir
	CMCicadaConfig.CMCicada.Listen.Port = "8081"
}

func TestAllowBashTaskDefaultsFalseAndEnvOverride(t *testing.T) {
	orig := CMCicadaConfig
	t.Cleanup(func() {
		CMCicadaConfig = orig
	})

	CMCicadaConfig = cmCicadaConfig{}
	t.Setenv("CICADA_ALLOW_BASH_TASK", "")
	applyEnvOverrides()
	if IsBashTaskAllowed() {
		t.Fatal("expected IsBashTaskAllowed() to default to false")
	}

	t.Setenv("CICADA_ALLOW_BASH_TASK", "true")
	applyEnvOverrides()
	if !IsBashTaskAllowed() {
		t.Fatal("expected IsBashTaskAllowed() to be true when CICADA_ALLOW_BASH_TASK=true")
	}

	t.Setenv("CICADA_ALLOW_BASH_TASK", "invalid")
	applyEnvOverrides()
	if IsBashTaskAllowed() {
		t.Fatal("expected IsBashTaskAllowed() to fail closed on invalid value")
	}
}

func TestAPIAuthFailFast(t *testing.T) {
	setupValidMinimalConfig(t)

	// Default enabled with empty credentials must fail fast.
	if err := checkCMCicadaConfigFile(); err == nil {
		t.Fatal("expected fail-fast error when API auth is enabled by default without credentials")
	} else if !strings.Contains(err.Error(), "cm-cicada.api.username") {
		t.Fatalf("unexpected error: %v", err)
	}

	CMCicadaConfig.CMCicada.API.Username = "admin"
	if err := checkCMCicadaConfigFile(); err == nil {
		t.Fatal("expected fail-fast error when password is empty")
	} else if !strings.Contains(err.Error(), "cm-cicada.api.password") {
		t.Fatalf("unexpected error: %v", err)
	}

	CMCicadaConfig.CMCicada.API.Password = "secret"
	if err := checkCMCicadaConfigFile(); err != nil {
		t.Fatalf("expected valid config with API credentials, got error: %v", err)
	}

	// Explicitly disabled allows empty credentials.
	CMCicadaConfig.CMCicada.API.Auth.Enabled = "false"
	CMCicadaConfig.CMCicada.API.Username = ""
	CMCicadaConfig.CMCicada.API.Password = ""
	if IsAPIAuthEnabled() {
		t.Fatal("expected IsAPIAuthEnabled() to be false")
	}
	if err := checkCMCicadaConfigFile(); err != nil {
		t.Fatalf("expected config to pass when API auth is explicitly disabled, got error: %v", err)
	}
}
