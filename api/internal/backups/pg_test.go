package backups

import (
	"errors"
	"testing"
)

func TestReasonForReportsFullStorage(t *testing.T) {
	full := stageError{"pg_dump could not back up the database", &toolError{tool: "pg_dump", err: errors.New("exit status 1"),
		stderr: "pg_dump: error: could not write to output file: No space left on device"}}
	if got := reasonFor(full, "backup failed"); got != "backup storage is full" {
		t.Fatalf("reason = %q, want backup storage is full", got)
	}
	other := stageError{"pg_dump could not back up the database", &toolError{tool: "pg_dump", err: errors.New("exit status 1")}}
	if got := reasonFor(other, "backup failed"); got != "pg_dump could not back up the database" {
		t.Fatalf("reason = %q", got)
	}
}

func TestToolErrorKeepsEveryMessageWithoutItsRows(t *testing.T) {
	err := newToolError("pg_restore", errors.New("exit status 1"), `pg_restore: error: COPY failed for table "users": ERROR:  check failed
DETAIL:  Failing row contains (1, secret
second line of the secret).
HINT:  Try again.
CONTEXT:  PL/pgSQL function f() line 4 at RAISE
COPY users, line 1: "secret"
pg_restore: warning: errors ignored on restore: 1
`)
	const want = `pg_restore: exit status 1: pg_restore: error: COPY failed for table "users": ERROR:  check failed
HINT:  Try again.
pg_restore: warning: errors ignored on restore: 1`
	if err.Error() != want {
		t.Errorf("error =\n%s\nwant\n%s", err, want)
	}
}

func TestRestoreListSkipsBackupHistoryHeartbeatsPurgesAndRiverTables(t *testing.T) {
	toc := `;
; Selected TOC Entries:
;
910; 1247 26090091 TYPE public river_job_state cms
274; 1255 26090211 FUNCTION public river_job_state_in_bitmask(bit, public.river_job_state) cms
217; 1259 26090028 TABLE public backups cms
219; 1259 26090111 TABLE public server_heartbeats cms
3755; 2606 26090112 CONSTRAINT public server_heartbeats server_heartbeats_pkey cms
231; 1259 26217458 TABLE public entries cms
262; 1259 26217710 TABLE public purge_generation_state cms
263; 1259 26217716 TABLE public purge_generations cms
4218; 0 0 SEQUENCE OWNED BY public river_job_id_seq cms
4155; 0 26090028 TABLE DATA public backups cms
4169; 0 26217458 TABLE DATA public entries cms
4164; 0 26217424 TABLE DATA public admin_sessions cms
4181; 0 26217710 TABLE DATA public purge_generation_state cms
4182; 0 26217716 TABLE DATA public purge_generations cms
3850; 1259 26217721 INDEX public purge_generations_generation_tag_idx cms
3749; 2606 26090065 CONSTRAINT public restore_drills restore_drills_pkey cms
3789; 2606 26217857 CONSTRAINT public entries entries_pkey cms
3741; 1259 26090045 INDEX public backups_created_idx cms
3951; 2606 26090071 FK CONSTRAINT public restore_drills restore_drills_pre_restore_backup_fkey cms
3952; 2606 26218263 FK CONSTRAINT public admin_sessions admin_sessions_user_id_fkey cms
`
	want := `;
; Selected TOC Entries:
;
231; 1259 26217458 TABLE public entries cms
4169; 0 26217458 TABLE DATA public entries cms
4164; 0 26217424 TABLE DATA public admin_sessions cms
3789; 2606 26217857 CONSTRAINT public entries entries_pkey cms
3952; 2606 26218263 FK CONSTRAINT public admin_sessions admin_sessions_user_id_fkey cms
`
	if got := restoreList(toc); got != want {
		t.Fatalf("restoreList =\n%s\nwant\n%s", got, want)
	}
}
