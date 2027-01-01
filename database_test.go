package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestDamagedCopiesAreRefused(t *testing.T) {
	path := oldDatabase(t, `INSERT INTO users(id,username) VALUES (1,'robin');
		WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<2000)
		INSERT INTO recipients(owner,name) SELECT 1,'Person '||i FROM n;`)
	if err := checkCopy(context.Background(), path); err != nil {
		t.Fatalf("a good copy was refused: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	torn := bytes.Clone(data)
	for i := len(torn) / 2; i < len(torn)/2+8192; i++ {
		torn[i] = 0
	}
	for name, content := range map[string][]byte{"short": data[:len(data)/2], "torn": torn, "empty pages": make([]byte, 8192)} {
		damaged := filepath.Join(t.TempDir(), "copy.db")
		if err := os.WriteFile(damaged, content, 0600); err != nil {
			t.Fatal(err)
		}
		if err := checkCopy(context.Background(), damaged); err == nil {
			t.Errorf("%s: a damaged copy was accepted", name)
		}
	}
}

func TestDatabaseSettings(t *testing.T) {
	a := testApp(t)
	for pragma, want := range map[string]string{"synchronous": "1", "busy_timeout": "10000", "journal_mode": "wal", "foreign_keys": "1", "secure_delete": "1"} {
		var got string
		if err := a.db.QueryRow(`PRAGMA ` + pragma).Scan(&got); err != nil || got != want {
			t.Errorf("%s is %q, want %q: %v", pragma, got, want, err)
		}
	}
}
