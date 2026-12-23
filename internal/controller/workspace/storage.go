package workspace

import (
	"context"
	"errors"
	"net/http"
	"path"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/forlwow/labherd/internal/runner"
)

type item struct {
	runner.Asset
	Projects []reference `json:"projects"`
	Detached bool        `json:"detached,omitempty"`
}
type observation struct {
	runner.Location
	ID string `json:"id"`
}
type storageView struct {
	Runner    *runner.Registration `json:"runner"`
	Assets    []*item              `json:"assets"`
	Locations []observation        `json:"locations"`
	Errors    map[string]string    `json:"errors"`
	Scanned   *time.Time           `json:"scanned_at"`
	Last      *runner.Job          `json:"last_job,omitempty"`
	Busy      bool                 `json:"busy"`
}

func catalogAssets(ctx context.Context, tx pgx.Tx, uid string) ([]*item, error) {
	result := []*item{}
	index := map[string]*item{}
	add := func(kind, id, name, source string) *item {
		if id == "" {
			id = fingerprint(kind, source)
		}
		if found := index[kind+id]; found != nil {
			return found
		}
		a := &item{Asset: runner.Asset{Kind: kind, ID: id, Name: name, Source: source}, Projects: []reference{}}
		index[kind+id] = a
		result = append(result, a)
		return a
	}
	for _, kind := range []resourceKind{environments, datasets} {
		rows, err := listResources(ctx, tx, uid, kind)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			if kind == environments {
				add("environment", r.ID, r.Name, r.Name)
			} else {
				add("dataset", r.ID, r.Name, r.Path)
			}
		}
	}
	projects, err := listProjects(ctx, tx, uid)
	if err != nil {
		return nil, err
	}
	for _, p := range projects {
		link := func(a *item) { a.Projects = append(a.Projects, reference{p.ID, p.Name, p.Revision, p.Archived}) }
		link(add("code", p.ID, p.Name, p.SourcePath))
		if p.Environment != "" {
			link(add("environment", *p.EnvironmentID, p.Environment, p.Environment))
		}
		if p.DatasetPath != "" {
			link(add("dataset", *p.DatasetID, path.Base(p.DatasetPath), p.DatasetPath))
		}
		for _, input := range p.Inputs {
			link(add("input", "", path.Base(input), input))
		}
		if p.OutputPath != "" {
			link(add("output", "", path.Base(p.OutputPath), p.OutputPath))
		}
	}
	return result, nil
}

func readReport(ctx context.Context, tx pgx.Tx, uid string) (runner.Report, *time.Time, error) {
	var report runner.Report
	var at *time.Time
	err := tx.QueryRow(ctx, "SELECT report,updated_at FROM storage_reports WHERE user_id=$1", uid).Scan(&report, &at)
	if errors.Is(err, pgx.ErrNoRows) {
		err = nil
	}
	return report, at, err
}

// A failed node check cannot establish that any old copy disappeared.
func saveReport(ctx context.Context, tx pgx.Tx, uid string, rep *runner.Report, removed *runner.Location) error {
	old, _, err := readReport(ctx, tx, uid)
	if err != nil {
		return err
	}
	if rep.SnapshotOnly {
		// A successful sync observes one project on one disk only. Keep the
		// other observations and their errors, including historical versions.
		if len(rep.Locations) != 1 || rep.Locations[0].Kind != "code" || !rep.Locations[0].Current {
			return errTarget
		}
		newest := rep.Locations[0]
		rep.Errors = old.Errors
		for _, loc := range old.Locations {
			if loc.Kind == "code" && loc.ID == newest.ID && loc.Node == newest.Node && loc.Root == newest.Root {
				if loc.Copy == newest.Copy {
					continue
				}
				loc.Current = false
			}
			rep.Locations = append(rep.Locations, loc)
		}
		rep.SnapshotOnly = false
		old.Locations = nil
	}
	known := map[string]bool{}
	for _, loc := range rep.Locations {
		known[fingerprint(loc.Node, loc.Path, loc.ID)] = true
	}
	for _, loc := range old.Locations {
		// An unrelated failure on the same host must not resurrect a copy
		// whose removal the Runner has positively acknowledged.
		if removed != nil && *removed == loc {
			continue
		}
		if rep.Errors[loc.Node] != "" && !known[fingerprint(loc.Node, loc.Path, loc.ID)] {
			loc.Unverified = true
			rep.Locations = append(rep.Locations, loc)
		}
	}
	_, err = tx.Exec(ctx, `INSERT INTO storage_reports(user_id,report) VALUES ($1,$2)
		ON CONFLICT(user_id) DO UPDATE SET report=excluded.report,updated_at=now()`, uid, rep)
	return err
}

func (v *storageView) loadInventory(ctx context.Context, tx pgx.Tx, uid string) error {
	var err error
	v.Assets, err = catalogAssets(ctx, tx, uid)
	if err != nil {
		return err
	}
	rep, at, err := readReport(ctx, tx, uid)
	if err != nil {
		return err
	}
	v.Scanned, v.Errors = at, rep.Errors
	v.Locations = []observation{}
	known := map[string]*item{}
	for _, a := range v.Assets {
		known[a.Kind+a.ID] = a
	}
	for _, loc := range rep.Locations {
		a := known[loc.Kind+loc.ID]
		if a == nil {
			if loc.Copy == "" {
				continue
			}
			a = &item{Asset: loc.Asset, Projects: []reference{}, Detached: true}
			v.Assets = append(v.Assets, a)
			known[loc.Kind+loc.ID] = a
		}
		if loc.Copy == "" && (a.Detached || a.Source != loc.Source) {
			continue
		}
		v.Locations = append(v.Locations, observation{loc, fingerprint(loc.Node, loc.Path, loc.Kind, loc.ID)[:24]})
	}
	return nil
}

func (v *storageView) load(ctx context.Context, tx pgx.Tx, uid string) error {
	if err := v.loadInventory(ctx, tx, uid); err != nil {
		return err
	}
	j, err := scanJob(tx.QueryRow(ctx, "SELECT "+jobFields+" FROM preparations WHERE user_id=$1 AND project_id IS NULL ORDER BY sequence_no DESC LIMIT 1", uid))
	if err == nil {
		if j.Request.StorageWork != nil {
			j.Request.StorageWork.Assets = nil
		}
		v.Last = &j
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	return tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM preparations WHERE user_id=$1 AND state IN ('queued','running'))", uid).Scan(&v.Busy)
}

type storageRequest struct {
	Action  string `json:"action"`
	ID      string `json:"id"`
	Node    string `json:"node_id"`
	Root    string `json:"root"`
	Confirm string `json:"confirm"`
}
type storagePreview struct {
	storageRequest
	From     *runner.Location `json:"from"`
	Projects []reference      `json:"projects"`
}

func (v *storageView) plan(req storageRequest, uid, rid string) (runner.Work, *storagePreview, error) {
	data := &runner.StorageWork{Owner: uid}
	work := runner.Work{Request: runner.Request{Action: req.Action, Target: runner.Target{Node: req.Node, Storage: req.Root}}, StorageWork: data}
	for _, a := range v.Assets {
		if !a.Detached {
			data.Assets = append(data.Assets, a.Asset)
		}
	}
	if req.Action == "scan" && req.ID+req.Root+req.Node+req.Confirm == "" {
		return work, nil, nil
	}
	if !slices.Contains([]string{"copy", "move", "clean"}, req.Action) {
		return work, nil, errTarget
	}
	for _, o := range v.Locations {
		if o.ID == req.ID && !o.Unverified {
			data.From = &o.Location
			break
		}
	}
	loc := data.From
	if loc == nil {
		return work, nil, errPreview
	}
	if loc.Copy == "" && (req.Action != "copy" || loc.Kind == "code") {
		return work, nil, errTarget
	}
	use := loc.Kind
	if use == "input" {
		use = "dataset"
	}
	// Saved observations can outlive the Runner configuration that produced them.
	if !slices.ContainsFunc(v.Runner.Nodes, func(n runner.Node) bool {
		if n.ID != loc.Node {
			return false
		}
		if loc.Copy == "" {
			// Exact original paths are private to the Runner.
			return true
		}
		return loc.Root != "" && slices.ContainsFunc(n.Storage, func(d runner.Directory) bool {
			return d.Mount == loc.Mount && matchesDirectory(d, use, loc.Root)
		})
	}) {
		return work, nil, errPreview
	}
	if req.Action == "clean" {
		if req.Node != "" || req.Root != "" {
			return work, nil, errTarget
		}
	} else {
		if req.Root == "" || (req.Node == loc.Node && req.Root == loc.Root) || !slices.ContainsFunc(v.Runner.Nodes, func(n runner.Node) bool {
			return n.ID == req.Node && hasDirectory(n.Storage, use, req.Root)
		}) {
			return work, nil, errTarget
		}
	}
	for _, a := range v.Assets {
		if a.Kind != loc.Kind || a.ID != loc.ID {
			continue
		}
		plan := &storagePreview{storageRequest: req, From: loc, Projects: a.Projects}
		plan.Confirm = ""
		key := fingerprint(uid, rid, plan, a.Asset)
		if req.Confirm == "" {
			plan.Confirm = key
			return work, plan, nil
		}
		if key == req.Confirm {
			data.Confirmation = key
			return work, nil, nil
		}
	}
	return work, nil, errPreview
}

// Rebuild the work at claim time. Changes to other projects only refresh
// the inventory. Changes to the confirmed source or its references cancel it.
func claimStorage(ctx context.Context, tx pgx.Tx, uid, rid string, inv *runner.Registration, work runner.Work) (runner.Work, error) {
	v := storageView{Runner: inv}
	if err := v.loadInventory(ctx, tx, uid); err != nil {
		return runner.Work{}, err
	}
	req := storageRequest{Action: work.Action, Node: work.Target.Node, Root: work.Target.Storage}
	if work.Action != "scan" {
		from := work.StorageWork.From
		if from == nil || work.StorageWork.Confirmation == "" {
			return runner.Work{}, errPreview
		}
		req.ID = fingerprint(from.Node, from.Path, from.Kind, from.ID)[:24]
		req.Confirm = work.StorageWork.Confirmation
	}
	resolved, _, err := v.plan(req, uid, rid)
	if err != nil {
		return runner.Work{}, err
	}
	if err = checkStoragePins(ctx, tx, uid, resolved); err != nil {
		return runner.Work{}, err
	}
	resolved.StorageWork.Confirmation = ""
	return resolved, nil
}

func (h *handler) storage(w http.ResponseWriter, r *http.Request, uid string) {
	var req storageRequest
	post := r.Method == http.MethodPost
	if post && !decode(r, &req) {
		fail(w, 400, "无效的存储请求")
		return
	}
	ctx := r.Context()
	var v storageView
	var output any = &v
	status := 200
	err := pgx.BeginFunc(ctx, h.store.db, func(tx pgx.Tx) error {
		rid, inv, err := refresh(ctx, tx, uid)
		if err != nil {
			return err
		}
		v.Runner = inv
		if err = v.load(ctx, tx, uid); err != nil || !post {
			return err
		}
		if inv == nil {
			return errOffline
		}
		if !inv.StorageOps {
			return errLegacy
		}
		if v.Busy {
			return errBusy
		}
		work, preview, err := v.plan(req, uid, rid)
		if err != nil {
			return err
		}
		if err = checkStoragePins(ctx, tx, uid, work); err != nil {
			return err
		}
		if preview != nil {
			output = preview
			return nil
		}
		job, err := scanJob(tx.QueryRow(ctx, `INSERT INTO preparations(user_id,runner_id,request)
			VALUES ($1,$2,$3) ON CONFLICT DO NOTHING RETURNING `+jobFields, uid, rid, work))
		if errors.Is(err, pgx.ErrNoRows) {
			return errBusy
		}
		if err != nil {
			return err
		}
		job.Request.StorageWork.Assets = nil
		output, status = job, 201
		return err
	})
	var pinned pinnedError
	switch {
	case errors.As(err, &pinned):
		fail(w, 409, pinned.Error())
	case errors.Is(err, errLegacy):
		fail(w, 409, "请升级个人 Runner 后重新连接")
	case errors.Is(err, errPreview):
		fail(w, 409, "位置或关联项目已变化，请重新盘点并确认")
	case errors.Is(err, errTarget):
		fail(w, 400, "请检查操作和目标盘用途。原件只读，源码请使用项目同步")
	case err != nil:
		h.runnerError(w, err)
	default:
		respond(w, status, output)
	}
}
