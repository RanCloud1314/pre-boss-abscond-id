package httpapi

import (
	"context"
	"database/sql"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func TestVerifyBlockedRespectsGraceDeadline(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	for _, q := range []string{
		`CREATE TABLE upstream_config (id INTEGER PRIMARY KEY, verify_enabled BOOLEAN, verify_grace_hours INTEGER, verify_app_id TEXT, verify_app_key TEXT, announcement TEXT)`,
		`CREATE TABLE users (id INTEGER PRIMARY KEY, verify_status INTEGER, certify_id TEXT, certify_deadline TIMESTAMP)`,
		`CREATE TABLE hosts (id INTEGER PRIMARY KEY, customer_id INTEGER, verify_required BOOLEAN)`,
		`INSERT INTO upstream_config VALUES(1,true,24,'','','')`,
		`INSERT INTO users VALUES(7,0,'',NULL)`,
		`INSERT INTO hosts VALUES(11,7,true)`,
	} {
		if _, err = db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	s := &Server{db: db}
	customerID := int64(7)
	h := hostRecord{CustomerID: &customerID, VerifyRequired: true}

	if s.verifyBlocked(context.Background(), h) {
		t.Fatal("newly required host was blocked before its grace deadline")
	}
	var deadline time.Time
	if err = db.QueryRow(`SELECT certify_deadline FROM users WHERE id=7`).Scan(&deadline); err != nil {
		t.Fatal(err)
	}
	if !deadline.After(time.Now()) {
		t.Fatalf("expected future deadline, got %v", deadline)
	}

	if _, err = db.Exec(`UPDATE users SET certify_deadline=? WHERE id=7`, time.Now().Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if !s.verifyBlocked(context.Background(), h) {
		t.Fatal("unverified host was not blocked after its grace deadline")
	}

	if _, err = db.Exec(`UPDATE users SET verify_status=1 WHERE id=7`); err != nil {
		t.Fatal(err)
	}
	if s.verifyBlocked(context.Background(), h) {
		t.Fatal("verified customer was blocked")
	}
}

func TestClearVerifyDeadlineAfterLastRequiredHostDeleted(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	for _, q := range []string{
		`CREATE TABLE users (id INTEGER PRIMARY KEY, verify_status INTEGER, certify_deadline TIMESTAMP)`,
		`CREATE TABLE hosts (id INTEGER PRIMARY KEY, customer_id INTEGER, verify_required BOOLEAN)`,
		`INSERT INTO users VALUES(7,0,CURRENT_TIMESTAMP)`,
	} {
		if _, err = db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	s := &Server{db: db}
	s.clearVerifyDeadlineIfUnused(context.Background(), 7)
	var deadline sql.NullTime
	if err = db.QueryRow(`SELECT certify_deadline FROM users WHERE id=7`).Scan(&deadline); err != nil {
		t.Fatal(err)
	}
	if deadline.Valid {
		t.Fatalf("expected cleared deadline, got %v", deadline.Time)
	}
}
