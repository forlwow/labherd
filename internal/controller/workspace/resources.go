package workspace

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type resourceKind string

const (
	environments resourceKind = "environments"
	datasets     resourceKind = "datasets"
)

type resourceInput struct {
	Name        string `json:"name"`
	Path        string `json:"path,omitempty"`
	Description string `json:"description"`
	Archived    bool   `json:"archived"`
	Revision    int64  `json:"revision"`
}

type resource struct {
	resourceInput
	ID        string    `json:"id"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (p *resourceInput) validate(kind resourceKind) string {
	p.Name = strings.TrimSpace(p.Name)
	p.Description = strings.TrimSpace(p.Description)
	if p.Name == "" || !validText(p.Name, 128) {
		return "请填写不超过 128 个字符的名称"
	}
	if !validText(p.Description, 256) {
		return "说明限 256 个字符，请勿包含换行或控制字符"
	}
	if kind == environments && p.Path != "" {
		return "Conda 环境只需填写环境名"
	}
	if kind == datasets && !validDirectory(p.Path) {
		return "请填写规范的数据集绝对路径，不能使用根目录"
	}
	return ""
}

type rowsQuerier interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

func readResource(row pgx.Row) (resource, error) {
	var res resource
	err := row.Scan(&res.ID, &res.Name, &res.Path, &res.Description, &res.Archived, &res.Revision, &res.UpdatedAt)
	return res, err
}

const (
	environmentFields = "id, name, ''::text, description, archived, revision, updated_at"
	datasetFields     = "id, name, path, description, archived, revision, updated_at"
)

func listResources(ctx context.Context, db rowsQuerier, userID string, kind resourceKind) ([]resource, error) {
	query := "SELECT " + environmentFields + " FROM environments"
	if kind == datasets {
		query = "SELECT " + datasetFields + " FROM datasets"
	}
	rows, err := db.Query(ctx, query+" WHERE user_id=$1 ORDER BY archived, name, id", userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []resource{}
	for rows.Next() {
		res, err := readResource(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, res)
	}
	return items, rows.Err()
}

func (s *Store) saveResource(ctx context.Context, userID string, kind resourceKind, id string, p resourceInput) (resource, error) {
	if id == "" {
		if kind == datasets {
			return readResource(s.db.QueryRow(ctx, `INSERT INTO datasets (user_id,name,path,description)
                VALUES ($1,$2,$3,$4) RETURNING `+datasetFields, userID, p.Name, p.Path, p.Description))
		}
		return readResource(s.db.QueryRow(ctx, `INSERT INTO environments (user_id,name,description)
            VALUES ($1,$2,$3) RETURNING `+environmentFields, userID, p.Name, p.Description))
	}
	if kind == datasets {
		return s.updateDataset(ctx, userID, id, p)
	}
	res, err := readResource(s.db.QueryRow(ctx, `UPDATE environments SET name=$4,description=$5,archived=$6,
            revision=revision+1,updated_at=now()
            WHERE user_id=$1 AND id=$2 AND revision=$3 RETURNING `+environmentFields,
		userID, id, p.Revision, p.Name, p.Description, p.Archived))
	if errors.Is(err, pgx.ErrNoRows) {
		var owned bool
		if err := s.db.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM environments WHERE user_id=$1 AND id=$2)", userID, id).Scan(&owned); err != nil {
			return resource{}, err
		}
		if owned {
			return resource{}, errStale
		}
	}
	return res, err
}

var errLinkedPaths = errors.New("dataset path conflicts with linked project")

func (s *Store) updateDataset(ctx context.Context, userID, id string, p resourceInput) (resource, error) {
	var saved resource
	// The references query needs a fresh snapshot after waiting for the dataset lock.
	opts := pgx.TxOptions{IsoLevel: pgx.ReadCommitted}
	err := pgx.BeginTxFunc(ctx, s.db, opts, func(tx pgx.Tx) error {
		// Take the lock before reading references in a separate statement, so a
		// concurrent project save must either be visible here or see the new path.
		var old string
		var rev int64
		if err := tx.QueryRow(ctx, "SELECT path,revision FROM datasets WHERE user_id=$1 AND id=$2 FOR UPDATE", userID, id).Scan(&old, &rev); err != nil {
			return err
		}
		if rev != p.Revision {
			return errStale
		}
		if old != p.Path {
			rows, err := tx.Query(ctx, "SELECT source_path,output_path,input_paths FROM projects WHERE user_id=$1 AND dataset_id=$2", userID, id)
			if err != nil {
				return err
			}
			var source, output string
			var inputs []string
			_, err = pgx.ForEachRow(rows, []any{&source, &output, &inputs}, func() error {
				if !validInputs(inputs, source, p.Path, output) || containsDir(p.Path, source) || containsDir(p.Path, output) || containsDir(output, p.Path) {
					return errLinkedPaths
				}
				return nil
			})
			if err != nil {
				return err
			}
		}
		var err error
		saved, err = readResource(tx.QueryRow(ctx, `UPDATE datasets SET name=$3,description=$4,archived=$5,path=$6,
		    revision=revision+1,updated_at=now() WHERE user_id=$1 AND id=$2 RETURNING `+datasetFields,
			userID, id, p.Name, p.Description, p.Archived, p.Path))
		return err
	})
	return saved, err
}

func (h *handler) resources(w http.ResponseWriter, r *http.Request, userID string, kind resourceKind) {
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		items, err := listResources(r.Context(), h.store.db, userID, kind)
		if err != nil {
			h.unavailable(w, err)
			return
		}
		respond(w, http.StatusOK, map[resourceKind][]resource{kind: items})
		return
	}
	id := r.PathValue("id")
	var input resourceInput
	if !decode(r, &input) || !validRevision(id, input.Revision, input.Archived) {
		fail(w, http.StatusBadRequest, "资源请求格式不正确")
		return
	}
	if message := input.validate(kind); message != "" {
		fail(w, http.StatusBadRequest, message)
		return
	}
	item, err := h.store.saveResource(r.Context(), userID, kind, id, input)
	var pgErr *pgconn.PgError
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		fail(w, http.StatusNotFound, "资源不存在")
	case errors.Is(err, errLinkedPaths):
		fail(w, http.StatusConflict, "新目录与关联项目的源码、输入或输出目录冲突，请检查关联项目（包括已归档项目）")
	case errors.Is(err, errStale):
		fail(w, http.StatusConflict, "资源已被更新，请重新打开后再修改")
	case errors.As(err, &pgErr) && pgErr.Code == "23505":
		fail(w, http.StatusConflict, "已有同名资源，请检查已归档记录或更换名称")
	case err != nil:
		h.unavailable(w, err)
	case id == "":
		respond(w, http.StatusCreated, item)
	default:
		respond(w, http.StatusOK, item)
	}
}
