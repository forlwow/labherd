package workspace

import (
	"context"
	"errors"
	"net/http"
	"path"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/forlwow/labherd/internal/runner"
)

// The browser can supply project metadata, never an owner, account or runner.
type projectInput struct {
	Inputs        []string `json:"input_paths,omitempty"`
	Name          string   `json:"name"`
	SourcePath    string   `json:"source_path"`
	Environment   string   `json:"environment"`
	EnvironmentID *string  `json:"environment_id"`
	DatasetID     *string  `json:"dataset_id"`
	DatasetPath   string   `json:"dataset_path"`
	OutputPath    string   `json:"output_path"`
	Command       string   `json:"command"`
	Archived      bool     `json:"archived"`
	Revision      int64    `json:"revision"`
}

type project struct {
	projectInput
	Target    runner.Target `json:"target"`
	ID        string        `json:"id"`
	UpdatedAt time.Time     `json:"updated_at"`
}

func validText(value string, maxLen int) bool {
	return utf8.RuneCountInString(value) <= maxLen && strings.IndexFunc(value, unicode.IsControl) == -1
}

func validDirectory(dir string) bool {
	return path.IsAbs(dir) && dir != "/" && dir == path.Clean(dir) && validText(dir, 1024)
}

// Compare complete path components on the development machine. The Controller
// has no access to that filesystem and must never try to resolve its links.
func containsDir(parent, dir string) bool {
	return parent != "" && (dir == parent || strings.HasPrefix(dir, parent+"/"))
}

func pathConflict(source, data, output string) error {
	switch {
	case containsDir(output, source):
		return errOutputSource
	case containsDir(data, source):
		return errDataSource
	case containsDir(output, data) || containsDir(data, output):
		return errDataOutput
	}
	return nil
}

func validRevision(id string, revision int64, archived bool) bool {
	if id == "" {
		return revision == 0 && !archived
	}
	return idPattern.MatchString(id) && revision > 0
}

func validLink(id *string, manual string) bool {
	return id == nil || *id == "" || (idPattern.MatchString(*id) && manual == "")
}

func (p *projectInput) validate() string {
	p.Name, p.Environment = strings.TrimSpace(p.Name), strings.TrimSpace(p.Environment)
	p.Command = strings.TrimSpace(p.Command)
	if p.Name == "" || !validText(p.Name, 80) {
		return "请填写不超过 80 个字符的项目名称"
	}
	for _, dir := range []string{p.SourcePath, p.DatasetPath, p.OutputPath} {
		if dir != "" && !validDirectory(dir) {
			return "目录须为规范的 Linux 绝对路径，不能使用根目录"
		}
	}
	if p.SourcePath == "" {
		return "请填写源码目录"
	}
	if !validLink(p.EnvironmentID, p.Environment) || !validLink(p.DatasetID, p.DatasetPath) {
		return "请选择已有资源或手动填写，不能同时指定两种来源"
	}
	if !validText(p.Environment, 128) || !validText(p.Command, 2048) {
		return "请检查环境名称和单行启动命令的长度或控制字符"
	}
	return ""
}

var (
	idPattern       = regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$`)
	errStale        = errors.New("stale revision")
	errArchived     = errors.New("cannot link archived resource")
	errMissingLink  = errors.New("resource not available")
	errLegacy       = errors.New("missing resource selection")
	errInputs       = errors.New("最多 16 个附加只读输入，请使用绝对路径，避免和其他输入、数据集或输出重叠，不能包含源码目录")
	errOutputSource = errors.New("输出目录不能等于或包含源码目录")
	errDataSource   = errors.New("数据集目录不能等于或包含源码目录")
	errDataOutput   = errors.New("数据集目录和输出目录不能相同或相互包含")
)

// Keep resolved names and paths in responses for existing clients. Linked
// projects store only the identifier, so an edit to a resource is visible everywhere.
const projectFields = `name, source_path,
    COALESCE((SELECT e.name FROM environments e WHERE e.user_id=projects.user_id AND e.id=projects.environment_id), environment),
    COALESCE((SELECT d.path FROM datasets d WHERE d.user_id=projects.user_id AND d.id=projects.dataset_id), dataset_path),
    output_path, command, archived, revision, id, updated_at,
    COALESCE(environment_id::text,''), COALESCE(dataset_id::text,''), target, input_paths`

func readProject(row pgx.Row) (project, error) {
	var p project
	err := row.Scan(&p.Name, &p.SourcePath, &p.Environment, &p.DatasetPath,
		&p.OutputPath, &p.Command, &p.Archived, &p.Revision, &p.ID, &p.UpdatedAt, &p.EnvironmentID, &p.DatasetID, &p.Target, &p.Inputs)
	return p, err
}

func listProjects(ctx context.Context, db rowsQuerier, userID string) ([]project, error) {
	rows, err := db.Query(ctx, "SELECT "+projectFields+" FROM projects WHERE user_id=$1 ORDER BY archived, updated_at DESC, id", userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []project{}
	for rows.Next() {
		p, err := readProject(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

type projectList struct {
	Projects     []project  `json:"projects"`
	Environments []resource `json:"environments"`
	Datasets     []resource `json:"datasets"`
}

func (s *Store) list(ctx context.Context, userID string) (projectList, error) {
	var result projectList
	// All three lists describe one snapshot, including archived projects and resources.
	opts := pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}
	err := pgx.BeginTxFunc(ctx, s.db, opts, func(tx pgx.Tx) error {
		var err error
		result.Projects, err = listProjects(ctx, tx, userID)
		if err != nil {
			return err
		}
		result.Environments, err = listResources(ctx, tx, userID, environments)
		if err != nil {
			return err
		}
		result.Datasets, err = listResources(ctx, tx, userID, datasets)
		return err
	})
	return result, err
}

func resolveLink(ctx context.Context, tx pgx.Tx, userID string, kind resourceKind, previous string, selected *string, manual string) (string, error) {
	if selected == nil {
		// An old editor must not silently detach resources it cannot display.
		if previous != "" {
			return "", errLegacy
		}
		return manual, nil
	}
	if *selected == "" || (*selected == previous && kind == environments) {
		return manual, nil
	}
	// A concurrent archive must serialize with a new link. Keep existing links intact.
	query := "SELECT archived, name FROM environments WHERE user_id=$1 AND id=$2 FOR SHARE"
	if kind == datasets {
		// Recheck unchanged references too. A shared dataset can move while a
		// project is being edited. Serialize with the dataset path update.
		query = "SELECT archived, path FROM datasets WHERE user_id=$1 AND id=$2 FOR SHARE"
	}
	var archived bool
	var dir string
	err := tx.QueryRow(ctx, query, userID, *selected).Scan(&archived, &dir)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", errMissingLink
	}
	if err != nil {
		return "", err
	}
	if archived && *selected != previous {
		return "", errArchived
	}
	return dir, nil
}

func (s *Store) save(ctx context.Context, userID, id string, p projectInput) (project, error) {
	var saved project
	opts := pgx.TxOptions{IsoLevel: pgx.ReadCommitted}
	err := pgx.BeginTxFunc(ctx, s.db, opts, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT id FROM users WHERE id=$1 FOR UPDATE", userID); err != nil {
			return err
		}
		var previousEnv, previousData string
		if id != "" {
			var rev int64
			var inputs []string
			if err := tx.QueryRow(ctx, `SELECT revision,COALESCE(environment_id::text,''),COALESCE(dataset_id::text,''),input_paths
                FROM projects WHERE user_id=$1 AND id=$2 FOR UPDATE`, userID, id).
				Scan(&rev, &previousEnv, &previousData, &inputs); err != nil {
				return err
			}
			if p.Inputs == nil {
				p.Inputs = inputs
			}
			if p.Revision != rev {
				return errStale
			}
		}
		if _, err := resolveLink(ctx, tx, userID, environments, previousEnv, p.EnvironmentID, p.Environment); err != nil {
			return err
		}
		dataPath, err := resolveLink(ctx, tx, userID, datasets, previousData, p.DatasetID, p.DatasetPath)
		if err != nil {
			return err
		}
		if err := pathConflict(p.SourcePath, dataPath, p.OutputPath); err != nil {
			return err
		}
		if !validInputs(p.Inputs, p.SourcePath, dataPath, p.OutputPath) {
			return errInputs
		}
		args := []any{userID, p.Name, p.SourcePath, p.Environment, p.DatasetPath, p.OutputPath, p.Command, p.EnvironmentID, p.DatasetID, p.Inputs}
		var row pgx.Row
		if id == "" {
			row = tx.QueryRow(ctx, `INSERT INTO projects
                (user_id,name,source_path,environment,dataset_path,output_path,command,environment_id,dataset_id,input_paths)
                VALUES ($1,$2,$3,$4,$5,$6,$7,NULLIF($8,'')::uuid,NULLIF($9,'')::uuid,COALESCE($10::text[],'{}')) RETURNING `+projectFields, args...)
		} else {
			args = append(args, id, p.Archived, p.Revision)
			row = tx.QueryRow(ctx, `UPDATE projects SET name=$2,source_path=$3,environment=$4,dataset_path=$5,
                output_path=$6,command=$7,environment_id=NULLIF($8,'')::uuid,dataset_id=NULLIF($9,'')::uuid,
                input_paths=$10,archived=$12,revision=revision+1,updated_at=now()
                WHERE user_id=$1 AND id=$11 AND revision=$13 RETURNING `+projectFields, args...)
		}
		saved, err = readProject(row)
		return err
	})
	return saved, err
}

func (h *handler) projects(w http.ResponseWriter, r *http.Request, userID string) {
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		list, err := h.store.list(r.Context(), userID)
		if err != nil {
			h.unavailable(w, err)
			return
		}
		respond(w, http.StatusOK, list)
		return
	}
	h.saveProject(w, r, userID)
}

func (h *handler) saveProject(w http.ResponseWriter, r *http.Request, userID string) {
	id := r.PathValue("id")
	var input projectInput
	if !decode(r, &input) || !validRevision(id, input.Revision, input.Archived) {
		fail(w, http.StatusBadRequest, "项目请求格式不正确")
		return
	}
	if message := input.validate(); message != "" {
		fail(w, http.StatusBadRequest, message)
		return
	}
	p, err := h.store.save(r.Context(), userID, id, input)
	var pgErr *pgconn.PgError
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		fail(w, http.StatusNotFound, "项目不存在")
	case errors.Is(err, errMissingLink):
		fail(w, http.StatusNotFound, "所选环境或数据集不存在")
	case errors.Is(err, errInputs), errors.Is(err, errOutputSource), errors.Is(err, errDataSource), errors.Is(err, errDataOutput):
		fail(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, errArchived):
		fail(w, http.StatusConflict, "所选资源已归档，请恢复后再选择")
	case errors.Is(err, errLegacy):
		fail(w, http.StatusConflict, "请刷新至新版工作区后再编辑关联资源的项目")
	case errors.Is(err, errStale):
		fail(w, http.StatusConflict, "项目已被更新，请重新打开后再修改")
	case errors.As(err, &pgErr) && pgErr.Code == "23505":
		fail(w, http.StatusConflict, "已有同名项目，请检查已归档项目或更换名称")
	case err != nil:
		h.unavailable(w, err)
	case id == "":
		respond(w, http.StatusCreated, p)
	default:
		respond(w, http.StatusOK, p)
	}
}

func validInputs(inputs []string, source, data, output string) bool {
	if len(inputs) > 16 {
		return false
	}
	seen := []string{data, output}
	for _, dir := range inputs {
		if !validDirectory(dir) || containsDir(dir, source) {
			return false
		}
		for _, other := range seen {
			if containsDir(dir, other) || containsDir(other, dir) {
				return false
			}
		}
		seen = append(seen, dir)
	}
	return true
}
