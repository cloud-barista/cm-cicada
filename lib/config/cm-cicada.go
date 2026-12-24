package config

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/cloud-barista/cm-cicada/common"
	"github.com/cloud-barista/cm-cicada/pkg/api/rest/model"
	"github.com/jollaman999/utils/fileutil"
	"gopkg.in/yaml.v3"
)

type cmCicadaConfig struct {
	CMCicada struct {
		TaskComponent struct {
			LoadExamples      string `yaml:"load_examples"`
			ExamplesDirectory string `yaml:"examples_directory"`
		} `yaml:"task_component"`
		WorkflowTemplate struct {
			TemplatesDirectory string `yaml:"templates_directory"`
		} `yaml:"workflow_template"`
		TaskTypesPath string `yaml:"task_types_path"`
		AirflowServer struct {
			Address       string             `yaml:"address"`
			UseTLS        string             `yaml:"use_tls"`
			SkipTLSVerify string             `yaml:"skip_tls_verify"`
			InitRetry     string             `yaml:"init_retry"`
			Timeout       string             `yaml:"timeout"`
			Username      string             `yaml:"username"`
			Password      string             `yaml:"password"`
			Connections   []model.Connection `yaml:"connections"`
		} `yaml:"airflow-server"`
		DAGDirectoryHost      string `yaml:"dag_directory_host"`
		DAGDirectoryContainer string `yaml:"dag_directory_container"`
		Listen                struct {
			Host string `yaml:"host"`
			Port string `yaml:"port"`
		} `yaml:"listen"`
		Security struct {
			AllowBashTask string `yaml:"allow_bash_task"`
		} `yaml:"security"`
		API struct {
			Auth struct {
				Enabled string `yaml:"enabled"`
			} `yaml:"auth"`
			Username string `yaml:"username"`
			Password string `yaml:"password"`
		} `yaml:"api"`
	} `yaml:"cm-cicada"`
}

var CMCicadaConfig cmCicadaConfig
var cmCicadaConfigFile = "cm-cicada.yaml"

func checkCMCicadaConfigFile() error {
	taskComponentLoadExamples, err := strconv.ParseBool(strings.ToLower(CMCicadaConfig.CMCicada.TaskComponent.LoadExamples))
	if err != nil {
		return errors.New("config error: cm-cicada.task_component.load_examples has invalid value")
	}
	if taskComponentLoadExamples {
		if CMCicadaConfig.CMCicada.TaskComponent.ExamplesDirectory == "" {
			return errors.New("config error: cm-cicada.task_component.examples_directory is empty")
		}
		if !fileutil.IsExist(CMCicadaConfig.CMCicada.TaskComponent.ExamplesDirectory) {
			return errors.New("config error: configured directory of cm-cicada.task_component.examples_directory is not exist (" +
				CMCicadaConfig.CMCicada.TaskComponent.ExamplesDirectory + ")")
		}
	}

	if CMCicadaConfig.CMCicada.WorkflowTemplate.TemplatesDirectory == "" {
		return errors.New("config error: cm-cicada.workflow_template.templates_directory is empty")
	}
	if !fileutil.IsExist(CMCicadaConfig.CMCicada.WorkflowTemplate.TemplatesDirectory) {
		return errors.New("config error: configured directory of cm-cicada.workflow_template.templates_directory is not exist (" +
			CMCicadaConfig.CMCicada.WorkflowTemplate.TemplatesDirectory + ")")
	}

	if CMCicadaConfig.CMCicada.TaskTypesPath == "" {
		CMCicadaConfig.CMCicada.TaskTypesPath = "./conf/task_types.yaml"
	}
	if !fileutil.IsExist(CMCicadaConfig.CMCicada.TaskTypesPath) {
		return errors.New("config error: cm-cicada.task_types_path file does not exist (" +
			CMCicadaConfig.CMCicada.TaskTypesPath + ")")
	}

	if CMCicadaConfig.CMCicada.AirflowServer.Address == "" {
		return errors.New("config error: cm-cicada.airflow-server.address is empty")
	}

	addrSplit := strings.Split(CMCicadaConfig.CMCicada.AirflowServer.Address, ":")
	if len(addrSplit) < 2 {
		return errors.New("config error: invalid cm-cicada.airflow-server.address must be {IP or IPv6 or Domain}:{Port} form")
	}
	port, err := strconv.Atoi(addrSplit[len(addrSplit)-1])
	if err != nil || port < 1 || port > 65535 {
		return errors.New("config error: cm-cicada.airflow-server.address has invalid port value")
	}
	addr, _ := strings.CutSuffix(CMCicadaConfig.CMCicada.AirflowServer.Address, ":"+strconv.Itoa(port))
	_, err = netip.ParseAddr(addr)
	if err != nil {
		_, err = net.LookupIP(addr)
		if err != nil {
			return errors.New("config error: cm-cicada.airflow-server.address has invalid address value " +
				"or can't find the domain (" + addr + ")")
		}
	}

	useTLS, err := strconv.ParseBool(strings.ToLower(CMCicadaConfig.CMCicada.AirflowServer.UseTLS))
	if err != nil {
		return errors.New("config error: cm-cicada.airflow-server.use_tls has invalid value")
	}
	if useTLS {
		_, err = strconv.ParseBool(strings.ToLower(CMCicadaConfig.CMCicada.AirflowServer.SkipTLSVerify))
		if err != nil {
			return errors.New("config error: cm-cicada.airflow-server.skip_tls_verify has invalid value")
		}
	}

	if CMCicadaConfig.CMCicada.AirflowServer.InitRetry == "" {
		return errors.New("config error: cm-cicada.airflow-server.init_retry is empty")
	}
	initRetry, err := strconv.Atoi(CMCicadaConfig.CMCicada.AirflowServer.InitRetry)
	if err != nil || initRetry < 0 {
		return errors.New("config error: cm-cicada.airflow-server.init_retry has invalid value")
	}

	if CMCicadaConfig.CMCicada.AirflowServer.Timeout == "" {
		return errors.New("config error: cm-cicada.airflow-server.timeout is empty")
	}
	timeout, err := strconv.Atoi(CMCicadaConfig.CMCicada.AirflowServer.Timeout)
	if err != nil || timeout < 1 {
		return errors.New("config error: cm-cicada.airflow-server.timeout has invalid value")
	}

	if CMCicadaConfig.CMCicada.AirflowServer.Username == "" {
		return errors.New("config error: cm-cicada.airflow-server.username is empty")
	}
	if CMCicadaConfig.CMCicada.AirflowServer.Password == "" {
		return errors.New("config error: cm-cicada.airflow-server.password is empty")
	}

	dagDirectoryHost := CMCicadaConfig.CMCicada.DAGDirectoryHost
	if dagDirectoryHost == "" {
		return errors.New("config error: cm-cicada.dag_directory_host is empty")
	}
	if !fileutil.IsExist(dagDirectoryHost) {
		return errors.New("Workflow directory (" + dagDirectoryHost + ") is not exist")
	}

	dagDirectoryAirflow := CMCicadaConfig.CMCicada.DAGDirectoryContainer
	if dagDirectoryAirflow == "" {
		CMCicadaConfig.CMCicada.DAGDirectoryContainer = dagDirectoryHost
	}

	if CMCicadaConfig.CMCicada.Listen.Port == "" {
		return errors.New("config error: cm-cicada.listen.port is empty")
	}
	port, err = strconv.Atoi(CMCicadaConfig.CMCicada.Listen.Port)
	if err != nil || port < 1 || port > 65535 {
		return errors.New("config error: cm-cicada.listen.port has invalid value")
	}

	if strings.TrimSpace(CMCicadaConfig.CMCicada.Security.AllowBashTask) == "" {
		CMCicadaConfig.CMCicada.Security.AllowBashTask = "false"
	}
	if _, err := strconv.ParseBool(strings.ToLower(strings.TrimSpace(CMCicadaConfig.CMCicada.Security.AllowBashTask))); err != nil {
		return errors.New("config error: cm-cicada.security.allow_bash_task has invalid value")
	}

	if strings.TrimSpace(CMCicadaConfig.CMCicada.API.Auth.Enabled) == "" {
		CMCicadaConfig.CMCicada.API.Auth.Enabled = "true"
	}
	apiAuthEnabled, err := strconv.ParseBool(strings.ToLower(strings.TrimSpace(CMCicadaConfig.CMCicada.API.Auth.Enabled)))
	if err != nil {
		return errors.New("config error: cm-cicada.api.auth.enabled has invalid value")
	}
	if apiAuthEnabled {
		if CMCicadaConfig.CMCicada.API.Username == "" {
			return errors.New("config error: cm-cicada.api.username is empty while API auth is enabled")
		}
		if CMCicadaConfig.CMCicada.API.Password == "" {
			return errors.New("config error: cm-cicada.api.password is empty while API auth is enabled")
		}
	}

	return nil
}

// applyEnvOverrides applies CICADA_* environment variables over YAML config values.
func applyEnvOverrides() {
	if v, ok := os.LookupEnv("CICADA_ALLOW_BASH_TASK"); ok {
		CMCicadaConfig.CMCicada.Security.AllowBashTask = v
	}
	if v, ok := os.LookupEnv("CICADA_LISTEN_HOST"); ok {
		CMCicadaConfig.CMCicada.Listen.Host = v
	}
	if v, ok := os.LookupEnv("CICADA_API_AUTH_ENABLED"); ok {
		CMCicadaConfig.CMCicada.API.Auth.Enabled = v
	}
	if v, ok := os.LookupEnv("CICADA_API_USERNAME"); ok {
		CMCicadaConfig.CMCicada.API.Username = v
	}
	if v, ok := os.LookupEnv("CICADA_API_PASSWORD"); ok {
		CMCicadaConfig.CMCicada.API.Password = v
	}
	if strings.TrimSpace(CMCicadaConfig.CMCicada.Security.AllowBashTask) == "" {
		CMCicadaConfig.CMCicada.Security.AllowBashTask = "false"
	}
	if strings.TrimSpace(CMCicadaConfig.CMCicada.API.Auth.Enabled) == "" {
		CMCicadaConfig.CMCicada.API.Auth.Enabled = "true"
	}
}

// IsBashTaskAllowed returns true only when bash task execution is explicitly enabled.
func IsBashTaskAllowed() bool {
	val := strings.TrimSpace(CMCicadaConfig.CMCicada.Security.AllowBashTask)
	if val == "" {
		return false
	}
	allowed, err := strconv.ParseBool(strings.ToLower(val))
	if err != nil {
		return false
	}
	return allowed
}

// IsAPIAuthEnabled returns true unless API auth is explicitly disabled.
func IsAPIAuthEnabled() bool {
	val := strings.TrimSpace(CMCicadaConfig.CMCicada.API.Auth.Enabled)
	if val == "" {
		return true
	}
	enabled, err := strconv.ParseBool(strings.ToLower(val))
	if err != nil {
		return true
	}
	return enabled
}

func readCMCicadaConfigFile() error {
	common.RootPath = os.Getenv(common.ModuleROOT)
	if len(common.RootPath) == 0 {
		if wd, err := os.Getwd(); err == nil {
			if fileutil.IsExist(filepath.Join(wd, "conf", cmCicadaConfigFile)) {
				common.RootPath = wd
			}
		}

		if len(common.RootPath) == 0 {
			homeDir, err := os.UserHomeDir()
			if err != nil {
				return err
			}

			common.RootPath = homeDir + "/." + strings.ToLower(common.ModuleName)
		}
	}

	err := fileutil.CreateDirIfNotExist(common.RootPath)
	if err != nil {
		return err
	}

	ex, err := os.Executable()
	if err != nil {
		return err
	}

	exPath := filepath.Dir(ex)
	configDir := exPath + "/conf"
	if !fileutil.IsExist(configDir) {
		if wd, err := os.Getwd(); err == nil {
			cwdConfigDir := filepath.Join(wd, "conf")
			if fileutil.IsExist(cwdConfigDir) {
				configDir = cwdConfigDir
			} else {
				configDir = common.RootPath + "/conf"
			}
		} else {
			configDir = common.RootPath + "/conf"
		}
	}

	data, err := os.ReadFile(configDir + "/" + cmCicadaConfigFile)
	if err != nil {
		return errors.New("can't find the config file (" + cmCicadaConfigFile + ")" + fmt.Sprintln() +
			"Must be placed in '." + strings.ToLower(common.ModuleName) + "/conf' directory " +
			"under user's home directory or 'conf' directory where running the binary " +
			"or 'conf' directory where placed in the path of '" + common.ModuleROOT + "' environment variable")
	}

	data, err = expandEnvRefs(data)
	if err != nil {
		return err
	}

	err = yaml.Unmarshal(data, &CMCicadaConfig)
	if err != nil {
		return err
	}

	applyEnvOverrides()

	err = checkCMCicadaConfigFile()
	if err != nil {
		return err
	}

	return nil
}

// envRefPattern matches a braced ${VAR} environment reference (the bare $VAR form
// is intentionally left alone so a literal '$' in a value is not touched).
var envRefPattern = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

// expandEnvRefs replaces every ${VAR} reference in the raw config with the value of
// environment variable VAR, so credentials — each Airflow connection's login and
// password, the Airflow server login — can be supplied the way the rest of the
// stack is wired via cm-mayfly instead of being written into this tracked file as
// literals. A reference to an unset variable is an error rather than an empty
// substitution: an empty credential still yields a valid-looking file whose service
// comes up healthy and then fails every workflow with an unhelpful "Unauthorized".
func expandEnvRefs(data []byte) ([]byte, error) {
	var missing []string
	seen := make(map[string]bool)

	out := envRefPattern.ReplaceAllFunc(data, func(match []byte) []byte {
		key := string(envRefPattern.FindSubmatch(match)[1])
		if v, ok := os.LookupEnv(key); ok {
			return []byte(v)
		}
		if !seen[key] {
			seen[key] = true
			missing = append(missing, key)
		}
		return match
	})

	if len(missing) > 0 {
		return nil, errors.New("config error: referenced environment variable(s) not set: " + strings.Join(missing, ", "))
	}
	return out, nil
}

func prepareCMCicadaConfig() error {
	err := readCMCicadaConfigFile()
	if err != nil {
		return err
	}

	return nil
}
