package airflow

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"time"

	"github.com/cloud-barista/cm-cicada/common"
	"github.com/cloud-barista/cm-cicada/dao"
	"github.com/cloud-barista/cm-cicada/lib/airflow/catalog"
	"github.com/cloud-barista/cm-cicada/lib/config"
	"github.com/cloud-barista/cm-cicada/pkg/api/rest/model"
	"github.com/jollaman999/utils/fileutil"
	"github.com/jollaman999/utils/logger"
	"gopkg.in/yaml.v3"
)

func ValidateWorkflow(workflow *model.Workflow) error {
	if workflow == nil {
		return errors.New("workflow is nil")
	}
	return checkWorkflow(workflow)
}

func checkWorkflow(workflow *model.Workflow) error {
	if err := validateTaskDependencyGraph(workflow.Data.TaskGroups); err != nil {
		return err
	}

	for _, tg := range workflow.Data.TaskGroups {
		for _, t := range tg.Tasks {
			taskComponent := dao.TaskComponentGetByName(t.TaskComponent)
			if taskComponent == nil {
				return errors.New("task component '" + t.TaskComponent + "' not found")
			}
		}
	}

	return nil
}

func validateTaskDependencyGraph(taskGroups []model.TaskGroup) error {
	taskNames := make(map[string]struct{})
	taskPathByName := make(map[string]string)
	dependenciesByTask := make(map[string][]string)

	for _, tg := range taskGroups {
		if tg.Name == "" {
			return errors.New("task group name should not be empty")
		}

		for _, t := range tg.Tasks {
			if t.Name == "" {
				return errors.New("task name should not be empty")
			}
			if _, exists := taskNames[t.Name]; exists {
				return errors.New("Duplicated task name: " + t.Name)
			}

			taskNames[t.Name] = struct{}{}
			taskPathByName[t.Name] = tg.Name + "." + t.Name
			dependenciesByTask[t.Name] = append([]string{}, t.Dependencies...)
		}
	}

	for taskName, deps := range dependenciesByTask {
		for _, dep := range deps {
			if taskName == dep {
				return errors.New("cycle dependency found in " + taskPathByName[taskName])
			}

			if _, exists := taskNames[dep]; !exists {
				return errors.New("wrong dependency found in " + taskPathByName[taskName] + " (" + dep + ")")
			}
		}
	}

	const (
		unvisited = 0
		visiting  = 1
		visited   = 2
	)

	visitState := make(map[string]int)
	var dfs func(taskName string) error
	dfs = func(taskName string) error {
		visitState[taskName] = visiting

		for _, dep := range dependenciesByTask[taskName] {
			switch visitState[dep] {
			case visiting:
				return errors.New("cycle dependency found in " + taskPathByName[taskName])
			case unvisited:
				if err := dfs(dep); err != nil {
					return err
				}
			}
		}

		visitState[taskName] = visited
		return nil
	}

	for taskName := range dependenciesByTask {
		if visitState[taskName] == unvisited {
			if err := dfs(taskName); err != nil {
				return err
			}
		}
	}

	return nil
}

func isTaskExist(workflow *model.Workflow, taskID string) bool {
	for _, tg := range workflow.Data.TaskGroups {
		for _, t := range tg.Tasks {
			if t.Name == taskID {
				return true
			}
		}
	}

	return false
}

// parseTaskReference interprets request_body as a reference to an upstream task's
// result. Forms:
//
//	"<task>"            -> (task, "",            true)  whole response
//	"<task>.<jsonpath>" -> (task, "$.<jsonpath>", true)  a specific item
//
// A bare JSONPath (already starting with "$") after the task name is kept as-is,
// so both "task.cloudInfraModel" and "task.$.data.node[0].id" work. ok is false
// when request_body is not a task reference (e.g. a literal JSON body).
func parseTaskReference(workflow *model.Workflow, requestBody string) (task string, jsonPath string, ok bool) {
	ref := strings.TrimSpace(requestBody)
	if ref == "" {
		return "", "", false
	}

	if isTaskExist(workflow, ref) {
		return ref, "", true
	}

	if idx := strings.Index(ref, "."); idx > 0 {
		name := ref[:idx]
		rest := ref[idx+1:]
		if rest != "" && isTaskExist(workflow, name) {
			return name, normalizeJSONPath(rest), true
		}
	}

	return "", "", false
}

// normalizeJSONPath turns a path fragment written after a task name into a full
// JSONPath, e.g. "cloudInfraModel" -> "$.cloudInfraModel". Fragments that already
// start with "$" are returned unchanged.
func normalizeJSONPath(path string) string {
	if strings.HasPrefix(path, "$") {
		return path
	}
	return "$." + path
}

// httpXcomTemplateRefRegexp matches "${<task>.<jsonpath>}" references embedded in
// a request_body template.
var httpXcomTemplateRefRegexp = regexp.MustCompile(`\$\{([^}]+)\}`)

// hasTemplateRef reports whether request_body embeds at least one
// "${<task>...}" placeholder that refers to an existing task in the workflow.
func hasTemplateRef(workflow *model.Workflow, requestBody string) bool {
	for _, match := range httpXcomTemplateRefRegexp.FindAllStringSubmatch(requestBody, -1) {
		ref := strings.TrimSpace(match[1])
		name := ref
		if idx := strings.Index(ref, "."); idx > 0 {
			name = ref[:idx]
		}
		if isTaskExist(workflow, name) {
			return true
		}
	}

	return false
}

// resolveTemplateXcomTaskIDs maps each task referenced by a "${<task>...}"
// placeholder in a request_body template to its Airflow task_id, so the operator
// can pull that task's XCom (placeholders use task names, but XCom is keyed by the
// Airflow task_id).
func resolveTemplateXcomTaskIDs(workflow *model.Workflow, template string, taskAirflowIDByName map[string]string) map[string]string {
	ids := make(map[string]string)

	for _, match := range httpXcomTemplateRefRegexp.FindAllStringSubmatch(template, -1) {
		ref := strings.TrimSpace(match[1])
		name := ref
		if idx := strings.Index(ref, "."); idx > 0 {
			name = ref[:idx]
		}
		if !isTaskExist(workflow, name) {
			continue
		}
		if id, ok := taskAirflowIDByName[name]; ok {
			ids[name] = id
		} else {
			ids[name] = name
		}
	}

	return ids
}

func parseEndpoint(pathParams map[string]string, queryParams map[string]string, endpoint string) (string, error) {
	pathParamKeys := reflect.ValueOf(pathParams).MapKeys()
	for _, key := range pathParamKeys {
		if pathParams[key.String()] == "" {
			return endpoint, fmt.Errorf("path parameter %s is empty", pathParams[key.String()])
		}
		endpoint = strings.ReplaceAll(endpoint, "{"+key.String()+"}", pathParams[key.String()])
	}

	queryParamKeys := reflect.ValueOf(queryParams).MapKeys()
	if len(queryParamKeys) > 0 {
		var queryParamsString string

		for _, key := range queryParamKeys {
			if queryParams[key.String()] == "" {
				continue
			}
			queryParamsString += fmt.Sprintf("%v=%v&", key.String(), queryParams[key.String()])
		}

		if queryParamsString != "" {
			queryParamsString = strings.TrimRight(queryParamsString, "&")

			if !strings.HasSuffix(endpoint, "?") {
				endpoint += "?"
			}
			endpoint += queryParamsString
		}
	}

	return endpoint, nil
}

func writeModelToYAMLFile(model any, filePath string) error {
	bytes, err := yaml.Marshal(model)
	if err != nil {
		return err
	}
	parsed := string(bytes)

	return fileutil.WriteFile(filePath, parsed)
}

func writeGustyYAMLs(workflow *model.Workflow) error {
	// 워크플로우를 Gusty용 DAG YAML로 변환하고, 기존 파일의 잔여물을 정리한다.
	if err := checkWorkflow(workflow); err != nil {
		return err
	}

	dagDir, err := ensureWorkflowDir(workflow)
	if err != nil {
		return err
	}

	if err := writeDAGMetadata(workflow, dagDir); err != nil {
		return err
	}

	taskAirflowIDByName := buildTaskAirflowIDByName(workflow)
	expectedTaskGroupDirs := make(map[string]struct{})
	expectedTaskFilePaths := make(map[string]struct{})
	for _, tg := range workflow.Data.TaskGroups {
		if err := writeTaskGroupYAML(
			workflow,
			dagDir,
			tg,
			taskAirflowIDByName,
			expectedTaskGroupDirs,
			expectedTaskFilePaths,
		); err != nil {
			return err
		}
	}

	// Safety guard: never wipe an existing DAG directory on an empty expected set.
	if len(expectedTaskGroupDirs) == 0 {
		return nil
	}

	if err := cleanupStaleDAGEntries(dagDir, expectedTaskGroupDirs, expectedTaskFilePaths); err != nil {
		return errors.New("failed to cleanup stale DAG files. (Error: " + err.Error() + ")")
	}

	return nil
}

// safeSubPath joins a single path segment onto baseDir and rejects traversal attempts.
func safeSubPath(baseDir, segment string) (string, error) {
	if segment == "" || segment == "." || segment == ".." || strings.ContainsAny(segment, "/\\") {
		return "", errors.New("invalid path segment: " + segment)
	}
	cleanBase := filepath.Clean(baseDir)
	joined := filepath.Clean(filepath.Join(cleanBase, segment))
	rel, err := filepath.Rel(cleanBase, joined)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", errors.New("path escapes base directory: " + segment)
	}
	return joined, nil
}

func ensureWorkflowDir(workflow *model.Workflow) (string, error) {
	// 워크플로우 전용 DAG 디렉터리를 보장한다.
	dagID := workflow.ID
	if workflow.WorkflowKey != "" {
		dagID = workflow.WorkflowKey
	}
	dagDir, err := safeSubPath(config.CMCicadaConfig.CMCicada.DAGDirectoryHost, dagID)
	if err != nil {
		return "", err
	}

	if err := fileutil.CreateDirIfNotExist(dagDir); err != nil {
		return "", errors.New("failed to create the Workflow directory (Workflow ID=" + workflow.ID +
			", Workflow Name=" + workflow.Name + ", Description: " + workflow.Data.Description)
	}
	return dagDir, nil
}

func writeDAGMetadata(workflow *model.Workflow, dagDir string) error {
	// DAG 메타데이터(METADATA.yml)를 기록한다.
	// 워크플로우에 active schedule이 있으면 Airflow가 알아서 1회 실행하도록
	// schedule="@once", start_date=run_at,  catchup=false 를 함께 기록한다.
	type defaultArgs struct {
		Owner         string `yaml:"owner"`
		StartDate     string `yaml:"start_date"`
		Retries       int    `yaml:"retries"`
		RetryDelaySec int    `yaml:"retry_delay_sec"`
	}

	var dagInfo struct {
		DefaultArgs    defaultArgs `yaml:"default_args"`
		Description    string      `yaml:"description"`
		DagDisplayName string      `yaml:"dag_display_name"`
		Schedule       string      `yaml:"schedule,omitempty"`
		Catchup        *bool       `yaml:"catchup,omitempty"`
	}

	startDate := time.Now().Format(time.DateOnly)
	if schedule, err := dao.WorkflowScheduleGetActive(workflow.ID); err == nil && schedule != nil {
		switch schedule.Type {
		case model.WorkflowScheduleTypeOnce:
			if schedule.RunAt != nil {
				startDate = schedule.RunAt.UTC().Format(time.RFC3339)
				dagInfo.Schedule = "@once"
				catchup := false
				dagInfo.Catchup = &catchup
			}
		case model.WorkflowScheduleTypeCron:
			if schedule.Cron != nil && *schedule.Cron != "" {
				dagInfo.Schedule = *schedule.Cron
				catchup := false
				dagInfo.Catchup = &catchup
			}
		}
	}

	dagInfo.DefaultArgs = defaultArgs{
		Owner:         strings.ToLower(common.ModuleName),
		StartDate:     startDate,
		Retries:       0,
		RetryDelaySec: 0,
	}
	dagInfo.Description = workflow.Data.Description
	dagInfo.DagDisplayName = workflow.Name

	filePath := filepath.Join(dagDir, "METADATA.yml")
	if err := writeModelToYAMLFile(dagInfo, filePath); err != nil {
		return errors.New("failed to write YAML file (FilePath: " + filePath + ", Error: " + err.Error() + ")")
	}
	return nil
}

func buildTaskAirflowIDByName(workflow *model.Workflow) map[string]string {
	// task name -> Airflow task_id(UUID) 매핑을 구성한다.
	taskAirflowIDByName := make(map[string]string)

	for _, tg := range workflow.Data.TaskGroups {
		for _, t := range tg.Tasks {
			taskAirflowID := t.Name
			if taskModel, err := dao.TaskGetByWorkflowIDAndName(workflow.ID, t.Name); err == nil {
				switch {
				case taskModel.TaskKey != "":
					taskAirflowID = taskModel.TaskKey
				case taskModel.ID != "":
					taskAirflowID = taskModel.ID
				}
			}
			taskAirflowIDByName[t.Name] = taskAirflowID
		}
	}

	return taskAirflowIDByName
}

func writeTaskGroupYAML(
	workflow *model.Workflow,
	dagDir string,
	tg model.TaskGroup,
	taskAirflowIDByName map[string]string,
	expectedTaskGroupDirs map[string]struct{},
	expectedTaskFilePaths map[string]struct{},
) error {
	// TaskGroup 메타데이터와 각 Task YAML을 생성한다.
	tgDirName := tg.ID
	if tgDirName == "" {
		tgDirName = tg.Name
	}
	tgDir, err := safeSubPath(dagDir, tgDirName)
	if err != nil {
		return err
	}
	expectedTaskGroupDirs[filepath.Clean(tgDir)] = struct{}{}
	if err := fileutil.CreateDirIfNotExist(tgDir); err != nil {
		return err
	}

	var taskGroupMeta struct {
		Tooltip         string `yaml:"tooltip"`
		TaskDisplayName string `yaml:"task_display_name"`
	}
	taskGroupMeta.Tooltip = tg.Description
	taskGroupMeta.TaskDisplayName = tg.Name

	metadataPath := filepath.Join(tgDir, "METADATA.yml")
	if err := writeModelToYAMLFile(taskGroupMeta, metadataPath); err != nil {
		return errors.New("failed to write YAML file (FilePath: " + metadataPath + ", Error: " + err.Error() + ")")
	}

	for _, t := range tg.Tasks {
		if err := writeTaskYAML(workflow, tgDir, t, taskAirflowIDByName, expectedTaskFilePaths); err != nil {
			return err
		}
	}

	return nil
}

func writeTaskYAML(
	workflow *model.Workflow,
	tgDir string,
	t model.Task,
	taskAirflowIDByName map[string]string,
	expectedTaskFilePaths map[string]struct{},
) error {
	// 단일 Task YAML을 생성하고, 예상 파일 목록에 등록한다.
	taskOptions, err := buildTaskOptions(workflow, t, taskAirflowIDByName)
	if err != nil {
		return err
	}

	taskOptions["dependencies"] = resolveDependencies(t.Dependencies, taskAirflowIDByName)

	if taskID, exists := taskAirflowIDByName[t.Name]; exists {
		taskOptions["task_id"] = taskID
	} else {
		taskOptions["task_id"] = t.Name
	}
	if t.Name != "" {
		taskOptions["task_display_name"] = t.Name
	}

	taskFileName := t.ID
	if taskFileName == "" {
		taskFileName = t.Name
	}
	filePath, err := safeSubPath(tgDir, taskFileName+".yml")
	if err != nil {
		return err
	}
	expectedTaskFilePaths[filepath.Clean(filePath)] = struct{}{}

	if err := writeModelToYAMLFile(taskOptions, filePath); err != nil {
		return errors.New("failed to write YAML file (FilePath: " + filePath + ", Error: " + err.Error() + ")")
	}

	return nil
}

func buildTaskOptions(
	workflow *model.Workflow,
	t model.Task,
	taskAirflowIDByName map[string]string,
) (map[string]any, error) {
	taskComponent := dao.TaskComponentGetByName(t.TaskComponent)
	if taskComponent == nil {
		return nil, errors.New("task component '" + t.TaskComponent + "' not found")
	}

	typeDef, ok := catalog.Get(taskComponent.Type)
	if !ok {
		return nil, errors.New("unknown task type in catalog: " + taskComponent.Type)
	}

	logger.Println(logger.INFO, true,
		fmt.Sprintf("task component name=%s type=%s spec=%v",
			taskComponent.Name, taskComponent.Type, taskComponent.Spec))

	switch taskComponent.Type {
	case "http":
		return buildHTTPTaskOptions(typeDef, taskComponent, t, workflow, taskAirflowIDByName)
	case "bash":
		return buildBashTaskOptions(typeDef, taskComponent, t)
	case "ssh":
		return buildSSHTaskOptions(typeDef, taskComponent, t)
	case "trigger_workflow":
		return buildTriggerWorkflowTaskOptions(typeDef, taskComponent, t)
	default:
		// Fallback: pass-through with operator class only.
		return map[string]any{"operator": typeDef.OperatorClass}, nil
	}
}

// xcomOperatorClass consumes an upstream task's XCom result as the request body.
const xcomOperatorClass = "local.JsonHttpRequestOperator"

// buildHTTPTaskOptions builds the options for an "http" task. The body source is
// inferred from request_body:
//   - a JSON body embedding "${<task>.<jsonpath>}" refs -> template mode
//     (compose fields from one or more upstream task results)
//   - an upstream task name "<task>"                    -> that task's whole response
//   - an upstream task ref "<task>.<jsonpath>"          -> a specific item of it
//   - anything else                                     -> a literal request body
//
// The first three modes pull upstream XCom via JsonHttpRequestOperator; the last
// uses the standard HttpOperator declared by the catalog type.
func buildHTTPTaskOptions(
	typeDef catalog.TaskTypeDef,
	c *model.TaskComponent,
	t model.Task,
	workflow *model.Workflow,
	taskAirflowIDByName map[string]string,
) (map[string]any, error) {
	merged := mergeSpecs(c.Spec, t.Spec)

	taskOptions := map[string]any{
		"http_conn_id": specString(merged, "api_connection_id"),
		"method":       specString(merged, "method"),
	}

	endpointTemplate := specString(merged, "endpoint")
	pathParams := specStringMap(merged, "path_params")
	queryParams := specStringMap(merged, "query_params")
	endpoint, err := parseEndpoint(pathParams, queryParams, endpointTemplate)
	if err != nil {
		return nil, err
	}
	taskOptions["endpoint"] = endpoint

	body := specString(merged, "request_body")

	// Template mode: request_body embeds "${<task>.<jsonpath>}" references.
	if hasTemplateRef(workflow, body) {
		taskOptions["operator"] = xcomOperatorClass
		taskOptions["data_template"] = body
		taskOptions["xcom_task_ids"] = resolveTemplateXcomTaskIDs(workflow, body, taskAirflowIDByName)
		return taskOptions, nil
	}

	// Reference mode: request_body is "<task>" or "<task>.<jsonpath>".
	if task, jsonPath, ok := parseTaskReference(workflow, body); ok {
		taskOptions["operator"] = xcomOperatorClass
		if id, ok := taskAirflowIDByName[task]; ok {
			taskOptions["xcom_task"] = id
		} else {
			taskOptions["xcom_task"] = task
		}
		if jsonPath != "" {
			taskOptions["xcom_path"] = jsonPath
		}
		return taskOptions, nil
	}

	// Literal mode: send request_body as-is with the standard HTTP operator.
	taskOptions["operator"] = typeDef.OperatorClass
	taskOptions["log_response"] = true
	if body != "" {
		taskOptions["data"] = body
	}

	headers := map[string]any{"Content-Type": "application/json"}
	if extra, ok := merged["headers"].(map[string]any); ok {
		for k, v := range extra {
			headers[k] = v
		}
	}
	taskOptions["headers"] = headers

	return taskOptions, nil
}

func buildBashTaskOptions(typeDef catalog.TaskTypeDef, c *model.TaskComponent, t model.Task) (map[string]any, error) {
	if !config.IsBashTaskAllowed() {
		return nil, errors.New("bash task type is disabled; set CICADA_ALLOW_BASH_TASK=true to enable")
	}
	merged := mergeSpecs(c.Spec, t.Spec)
	cmd := specString(merged, "bash_command")
	if cmd == "" {
		return nil, errors.New("bash task is missing spec.bash_command")
	}
	return map[string]any{
		"operator":     typeDef.OperatorClass,
		"bash_command": cmd,
	}, nil
}

func buildSSHTaskOptions(typeDef catalog.TaskTypeDef, c *model.TaskComponent, t model.Task) (map[string]any, error) {
	merged := mergeSpecs(c.Spec, t.Spec)
	connID := specString(merged, "ssh_conn_id")
	if connID == "" {
		return nil, errors.New("ssh task is missing spec.ssh_conn_id")
	}
	cmd := specString(merged, "command")
	if cmd == "" {
		return nil, errors.New("ssh task is missing spec.command")
	}
	return map[string]any{
		"operator":    typeDef.OperatorClass,
		"ssh_conn_id": connID,
		"command":     cmd,
	}, nil
}

func buildTriggerWorkflowTaskOptions(typeDef catalog.TaskTypeDef, c *model.TaskComponent, t model.Task) (map[string]any, error) {
	merged := mergeSpecs(c.Spec, t.Spec)
	taskOptions := map[string]any{
		"operator": typeDef.OperatorClass,
	}
	for k, v := range merged {
		taskOptions[k] = v
	}
	if _, ok := taskOptions["trigger_dag_id"]; !ok {
		return nil, errors.New("trigger_workflow task is missing trigger_dag_id")
	}
	return taskOptions, nil
}

// mergeSpecs returns a new Spec that contains all keys from base, overridden
// by keys from override (task-level wins over component-level).
func mergeSpecs(base, override model.Spec) model.Spec {
	out := model.Spec{}
	for k, v := range base {
		out[k] = v
	}
	for k, v := range override {
		out[k] = v
	}
	return out
}

// specStringMap extracts a map[string]string from a Spec value.
// Accepts both map[string]string and map[string]any (string-valued).
func specStringMap(s model.Spec, key string) map[string]string {
	if s == nil {
		return nil
	}
	v, ok := s[key]
	if !ok {
		return nil
	}
	switch m := v.(type) {
	case map[string]string:
		return m
	case map[string]any:
		out := make(map[string]string, len(m))
		for k, val := range m {
			if str, ok := val.(string); ok {
				out[k] = str
			} else {
				out[k] = fmt.Sprint(val)
			}
		}
		return out
	}
	return nil
}

func specString(s model.Spec, key string) string {
	if s == nil {
		return ""
	}
	v, ok := s[key]
	if !ok {
		return ""
	}
	if str, ok := v.(string); ok {
		return str
	}
	return fmt.Sprint(v)
}

func resolveDependencies(dependencies []string, taskAirflowIDByName map[string]string) []string {
	// 의존성 이름을 Airflow task_id로 치환한다.
	resolved := make([]string, 0, len(dependencies))
	for _, dep := range dependencies {
		if depID, exists := taskAirflowIDByName[dep]; exists {
			resolved = append(resolved, depID)
		} else {
			resolved = append(resolved, dep)
		}
	}
	return resolved
}

func cleanupStaleDAGEntries(
	dagDir string,
	expectedTaskGroupDirs map[string]struct{},
	expectedTaskFilePaths map[string]struct{},
) error {
	// 현재 워크플로우에 없는 잔여 TaskGroup/Task 파일을 정리한다.
	normalizedTaskGroupDirs := make(map[string]struct{}, len(expectedTaskGroupDirs))
	for path := range expectedTaskGroupDirs {
		normalizedTaskGroupDirs[filepath.Clean(path)] = struct{}{}
	}
	normalizedTaskFilePaths := make(map[string]struct{}, len(expectedTaskFilePaths))
	for path := range expectedTaskFilePaths {
		normalizedTaskFilePaths[filepath.Clean(path)] = struct{}{}
	}

	entries, err := os.ReadDir(dagDir)
	if err != nil {
		return err
	}

	for _, entry := range entries {
		path := filepath.Clean(filepath.Join(dagDir, entry.Name()))
		if entry.IsDir() {
			if _, exists := normalizedTaskGroupDirs[path]; !exists {
				if err := os.RemoveAll(path); err != nil {
					return err
				}
				continue
			}

			if err := cleanupStaleTaskFilesInGroup(path, normalizedTaskFilePaths); err != nil {
				return err
			}
			continue
		}

		// Keep workflow metadata and remove stale top-level YAML files.
		if strings.EqualFold(entry.Name(), "METADATA.yml") {
			continue
		}
		if strings.EqualFold(filepath.Ext(entry.Name()), ".yml") {
			if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
	}

	return nil
}

func cleanupStaleTaskFilesInGroup(groupDir string, expectedTaskFilePaths map[string]struct{}) error {
	// TaskGroup 디렉터리 내 잔여 Task YAML 파일을 정리한다.
	entries, err := os.ReadDir(groupDir)
	if err != nil {
		return err
	}

	for _, entry := range entries {
		path := filepath.Join(groupDir, entry.Name())
		if entry.IsDir() {
			// Nested directories are not expected in a task-group folder.
			if err := os.RemoveAll(path); err != nil {
				return err
			}
			continue
		}

		if strings.EqualFold(entry.Name(), "METADATA.yml") {
			continue
		}
		if !strings.EqualFold(filepath.Ext(entry.Name()), ".yml") {
			continue
		}
		if _, exists := expectedTaskFilePaths[path]; exists {
			continue
		}

		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
	}

	return nil
}
