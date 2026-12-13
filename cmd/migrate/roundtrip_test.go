package main

import (
	"context"
	"database/sql"
	"io"
	"log/slog"
	"testing"

	"github.com/pressly/goose/v3"
	"mobile-backend/db/migrations"
)

func sessionSchema(t *testing.T, db *sql.DB, ctx context.Context) []string {
	t.Helper()
	rows, err := db.QueryContext(ctx, `
 SELECT 'column:'||attname||':'||format_type(atttypid,atttypmod)||':'||attnotnull||':'||
 COALESCE(pg_get_expr(d.adbin,d.adrelid),'')
 FROM pg_attribute a LEFT JOIN pg_attrdef d ON d.adrelid=a.attrelid AND d.adnum=a.attnum
 WHERE a.attrelid='sessions'::regclass AND a.attnum>0 AND NOT a.attisdropped
 UNION ALL SELECT 'constraint:'||conname||':'||pg_get_constraintdef(oid)
 FROM pg_constraint WHERE conrelid='sessions'::regclass
 UNION ALL SELECT 'index:'||indexname||':'||indexdef
 FROM pg_indexes WHERE schemaname=current_schema() AND tablename='sessions'
 ORDER BY 1`)
	if err != nil {
		t.Fatal("cannot inspect restored session columns/defaults/constraints/indexes")
	}
	defer rows.Close()
	var result []string
	for rows.Next() {
		var s string
		if rows.Scan(&s) != nil {
			t.Fatal("schema scan failed")
		}
		result = append(result, s)
	}
	if rows.Err() != nil || len(result) < 10 {
		t.Fatal("incomplete session structure snapshot")
	}
	return result
}

func businessData(t *testing.T, db *sql.DB, ctx context.Context) []string {
	t.Helper()
	result := []string{}
	for _, table := range []string{"users", "chats", "chat_members", "messages"} {
		rows, err := db.QueryContext(ctx, "SELECT row_to_json(t)::text FROM "+table+" t ORDER BY row_to_json(t)::text")
		if err != nil {
			t.Fatal("business table disappeared during migration")
		}
		count := 0
		for rows.Next() {
			var value string
			if rows.Scan(&value) != nil {
				t.Fatal("data scan failed")
			}
			result = append(result, table+value)
			count++
		}
		err = rows.Err()
		rows.Close()
		if err != nil || count == 0 {
			t.Fatal("business fixture missing during migration")
		}
	}
	return result
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestPostgresMigrationThreeDownTwoDownOneAndReapply(t *testing.T) {
	db, ctx := migrationPostgresFixture(t)
	provider, err := goose.NewProvider(goose.DialectPostgres, db, migrations.Files,
		goose.WithDisableGlobalRegistry(true), goose.WithSlog(slog.New(slog.NewTextHandler(io.Discard, nil))))
	if err != nil {
		t.Fatal("cannot load actual embedded migrations")
	}
	if _, err = provider.UpTo(ctx, 1); err != nil {
		t.Fatal("cannot apply version 1")
	}
	v1 := sessionSchema(t, db, ctx)
	if _, err = db.ExecContext(ctx, `
 INSERT INTO users(id,username,display_name,password_hash,created_at) VALUES
 ('00000000-0000-4000-8000-000000000001','roundtrip_user','Roundtrip','synthetic-hash','2026-01-01T00:00:00Z');
 INSERT INTO chats(id,title,created_at) VALUES
 ('00000000-0000-4000-8000-000000000002','Roundtrip','2026-01-01T00:00:00Z');
 INSERT INTO chat_members VALUES('00000000-0000-4000-8000-000000000002','00000000-0000-4000-8000-000000000001');
 INSERT INTO messages(id,chat_id,sender_id,text,created_at) VALUES
 ('00000000-0000-4000-8000-000000000003','00000000-0000-4000-8000-000000000002','00000000-0000-4000-8000-000000000001','Keep this message','2026-01-01T00:00:00Z');
 INSERT INTO sessions VALUES(decode(repeat('ab',32),'hex'),'00000000-0000-4000-8000-000000000001','2026-01-01T00:00:00Z','2026-01-02T00:00:00Z',NULL);
 `); err != nil {
		t.Fatal("cannot create migration preservation fixtures")
	}
	original := businessData(t, db, ctx)
	if _, err = provider.UpTo(ctx, 2); err != nil {
		t.Fatal("cannot apply version 2")
	}
	v2 := sessionSchema(t, db, ctx)
	assertVersion := func(want int64) {
		t.Helper()
		got, e := provider.GetDBVersion(ctx)
		if e != nil || got != want {
			t.Fatalf("want migration version %d, got %d", want, got)
		}
		if !equalStrings(original, businessData(t, db, ctx)) {
			t.Fatal("migration changed unrelated users/chats/members/messages")
		}
	}
	assertAbsent := func() {
		t.Helper()
		var absent bool
		if db.QueryRowContext(ctx, "SELECT to_regclass('sessions') IS NULL").Scan(&absent) != nil || !absent {
			t.Fatal("version 3 must remove SQL sessions")
		}
	}
	if _, err = provider.Up(ctx); err != nil {
		t.Fatal("cannot migrate to latest version")
	}
	assertVersion(migrationCount)
	assertAbsent()
	if _, err = provider.DownTo(ctx, 2); err != nil {
		t.Fatal("latest -> 2 failed")
	}
	assertVersion(2)
	if !equalStrings(v2, sessionSchema(t, db, ctx)) {
		t.Fatal("3 -> 2 did not restore exact version-2 session columns, defaults, keys, FK, CHECK and indexes")
	}
	var count int
	if db.QueryRowContext(ctx, "SELECT count(*) FROM sessions").Scan(&count) != nil || count != 0 {
		t.Fatal("rollback must restore an empty sessions table; deleted credentials cannot be resurrected")
	}
	if _, err = db.ExecContext(ctx, `INSERT INTO sessions(token_hash,user_id,expires_at) VALUES(decode(repeat('cd',32),'hex'),'00000000-0000-4000-8000-000000000001',now()+interval '1 hour')`); err != nil {
		t.Fatal("restored table/default/FK cannot accept a valid session")
	}
	for _, statement := range []string{
		`INSERT INTO sessions(token_hash,user_id,expires_at) VALUES(decode(repeat('ef',32),'hex'),'00000000-0000-4000-8000-000000000099',now()+interval '1 hour')`,
		`INSERT INTO sessions(token_hash,user_id,expires_at) VALUES(decode(repeat('ef',32),'hex'),'00000000-0000-4000-8000-000000000001',now()-interval '1 hour')`,
		`INSERT INTO sessions(token_hash,user_id,expires_at) VALUES(decode(repeat('cd',32),'hex'),'00000000-0000-4000-8000-000000000001',now()+interval '1 hour')`,
	} {
		if _, err = db.ExecContext(ctx, statement); err == nil {
			t.Fatal("restored table lost FK, expiry CHECK or primary key")
		}
	}
	if _, err = provider.DownTo(ctx, 1); err != nil {
		t.Fatal("2 -> 1 failed")
	}
	assertVersion(1)
	if !equalStrings(v1, sessionSchema(t, db, ctx)) {
		t.Fatal("2 -> 1 did not restore original sessions structure without created_at default")
	}
	if _, err = provider.Up(ctx); err != nil {
		t.Fatal("1 -> latest reapplication failed")
	}
	assertVersion(migrationCount)
	assertAbsent()
}
