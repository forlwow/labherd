package workspace

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/forlwow/labherd/migrations"
)

// Check returns a fixed diagnostic code for the local maintenance command.
// No database details or individual users are exposed to anonymous visitors.
func (s *Store) Check(ctx context.Context) string {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return "unavailable"
	}
	// Never commit probe records, even if a later check fails.
	defer func() { _ = tx.Rollback(ctx) }()
	current, err := migrations.Current(ctx, tx)
	if err != nil {
		return checkFailure(err)
	}
	if !current {
		return "migration_required"
	}
	// Verify the actual columns used for reads, even if migrations are marked
	// as applied. LIMIT 0 checks the projections without reading user records.
	for _, query := range []string{
		"SELECT id,username,password_hash,role,disabled,is_admin,updated_at FROM users",
		"SELECT user_id,node_id,account,ssh_host,revision,last_check,checked_at FROM server_accounts",
		"SELECT id,user_id,token_hash,expires_at,created_at FROM sessions",
		"SELECT " + projectFields + " FROM projects",
		"SELECT user_id,report,updated_at FROM storage_reports",
		"SELECT id,user_id,session_id,secret_hash,inventory,updated_at FROM runners",
		"SELECT sequence_no,id,user_id,runner_id,project_id,request,state,result,created_at,updated_at FROM preparations",
		"SELECT " + runFields + ",user_id,project_id FROM runs",
		"SELECT " + resultFields + ",user_id,runner_id FROM result_tasks",
		"SELECT id,user_id,run_id,kind,message,is_read,created_at,updated_at FROM notifications",
		"SELECT " + environmentFields + " FROM environments",
		"SELECT " + datasetFields + " FROM datasets",
	} {
		if _, err := tx.Exec(ctx, query+" LIMIT 0"); err != nil {
			return checkFailure(err)
		}
	}
	// Use the same tables and role as real requests, including the linked
	// resource columns. The disabled account is invisible outside this transaction.
	result, err := tx.Exec(ctx, `WITH account AS (
	    INSERT INTO users(username,password_hash,role,disabled)
	    VALUES ('check-' || gen_random_uuid(), ''::bytea, 'user', true) RETURNING id
	), mapping AS (
	    INSERT INTO server_accounts(user_id,node_id,account,ssh_host)
	    SELECT id,'check','check','check' FROM account
	), auth AS (
	    INSERT INTO sessions(user_id,token_hash,expires_at)
	    SELECT id,uuid_send(gen_random_uuid()),now() FROM account RETURNING id,user_id
	), inventory AS (
	    INSERT INTO storage_reports(user_id,report) SELECT id,'{}' FROM account
	), worker AS (
	    INSERT INTO runners(user_id,session_id,secret_hash,inventory)
	    SELECT user_id,id,uuid_send(gen_random_uuid()),'{}' FROM auth RETURNING id
	), env AS (
	    INSERT INTO environments(user_id,name) SELECT id,'check' FROM account RETURNING id
	), data AS (
	    INSERT INTO datasets(user_id,name,path) SELECT id,'check','/data' FROM account RETURNING id
	), project AS (
	    INSERT INTO projects(user_id,name,source_path,environment,dataset_path,output_path,command,environment_id,dataset_id)
	    SELECT account.id,'check','/src','','','/out','',env.id,data.id FROM account,env,data RETURNING user_id,id
	), experiment AS (
	    INSERT INTO runs(user_id,runner_id,project_id,project_binding,spec)
	    SELECT project.user_id,worker.id,project.id,'check','{}' FROM project,worker RETURNING id,user_id,runner_id
	), transfer AS (
	    INSERT INTO result_tasks(user_id,runner_id,run_id,request)
	    SELECT user_id,runner_id,id,'{"action":"pull"}' FROM experiment
	), notice AS (
	    INSERT INTO notifications(user_id,run_id,kind,message)
	    SELECT user_id,id,'check','check' FROM experiment
	)
	INSERT INTO preparations(user_id,runner_id,project_id,request)
	SELECT project.user_id,worker.id,project.id,'{}' FROM project,worker`)
	if err != nil {
		return checkFailure(err)
	}
	if result.RowsAffected() != 1 {
		return "write_failed"
	}
	if err := tx.Rollback(ctx); err != nil {
		return "unavailable"
	}
	return "ready"
}

func checkFailure(err error) string {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || strings.HasPrefix(pgErr.Code, "08") || strings.HasPrefix(pgErr.Code, "57") {
		return "unavailable"
	}
	if pgErr.Code == "42P01" || pgErr.Code == "42703" {
		return "migration_required"
	}
	return "write_failed"
}
