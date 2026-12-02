package main

import (
	"bytes"
	"database/sql"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const repairTestQA = "qa@example.test"

func repairTestInput(i int) ([]byte, map[string]string) {
	eligible := map[string]string{repairTestQA: "12/4"}
	var buf bytes.Buffer
	buf.WriteString("# preserve this comment and spacing\n\n")
	for n := 0; n < 46; n++ {
		a := fmt.Sprintf("person-%02d@example.test", n)
		eligible[a] = "12/4"
		v := "1"
		if i == 1 {
			v = a
		}
		fmt.Fprintf(&buf, "%s\t %s\n", a, v)
	}
	if i == 1 {
		buf.WriteString("alias@example.test person-01@example.test,person-02@example.test\n")
		buf.WriteString("other@example.test person-03@example.test\n")
	}
	return buf.Bytes(), eligible
}

func TestDashboardPostfixMapPreservesOtherGrantsAndRejectsDrift(t *testing.T) {
	for i := 0; i < 2; i++ {
		old, eligible := repairTestInput(i)
		next, p, err := dashMailCandidate(i, old, repairTestQA, eligible)
		if err != nil || !bytes.HasPrefix(next, old) {
			t.Fatalf("original rows changed %v", err)
		}
		entries, err := dashMapRows(next)
		if err != nil || p.AfterRows != dashRowsHash(entries) || entries[repairTestQA] == "" {
			t.Fatal("candidate lookup mismatch")
		}
		for _, bad := range [][]byte{
			bytes.Replace(old, []byte("person-00@"), []byte("different@"), 1),
			bytes.Replace(old, []byte("person-00@example.test\t"), []byte(repairTestQA+"\t"), 1),
			append(bytes.Clone(old), []byte(dashNegativeAddress+" 1\n")...),
			append(bytes.Clone(old), []byte("extra@example.test extra@example.test\n")...),
			append(bytes.Clone(old), []byte("person-00@example.test wrong\n")...),
		} {
			if _, _, err := dashMailCandidate(i, bad, repairTestQA, eligible); err == nil {
				t.Fatal("drift approved")
			}
		}
	}
}

func TestDashboardPostfixRepairForwardOnlyStates(t *testing.T) {
	var steps [2][3]dashboardMailMap
	for i := 0; i < 2; i++ {
		old, eligible := repairTestInput(i)
		rows, _ := dashMapRows(old)
		m := dashboardMailMap{source: old, db: []byte("original immutable db"), dump: rows}
		p, err := dashClassifyMap(i, &m, repairTestQA, eligible, nil)
		if err != nil {
			t.Fatal(err)
		}
		steps[i][0] = m
		m.source = bytes.Clone(m.nextSource)
		_, err = dashClassifyMap(i, &m, repairTestQA, eligible, &p)
		if err != nil || !m.sourceDone || m.dbDone {
			t.Fatal("source-only retry", err)
		}
		steps[i][1] = m
		m.dump, _ = dashMapRows(m.nextSource)
		m.db = []byte("recompiled database identity")
		_, err = dashClassifyMap(i, &m, repairTestQA, eligible, &p)
		if err != nil || !m.dbDone {
			t.Fatal("completed retry", err)
		}
		steps[i][2] = m
		for _, change := range []func(*dashboardMailMap){
			func(c *dashboardMailMap) {
				c.dump = maps.Clone(c.dump)
				c.dump["alias@example.test"] = "different@example.test"
			},
			func(c *dashboardMailMap) { c.source = append(bytes.Clone(old), []byte("# other editor\n")...) },
			func(c *dashboardMailMap) { c.source = old; c.sourceDone = false; c.dbDone = false },
		} {
			c := m
			change(&c)
			if _, err := dashClassifyMap(i, &c, repairTestQA, eligible, &p); err == nil {
				t.Fatal("partial state drift accepted")
			}
		}
		baseline := steps[i][0]
		baseline.db = []byte("other database with old rows")
		if _, err := dashClassifyMap(i, &baseline, repairTestQA, eligible, &p); err == nil {
			t.Fatal("old database byte drift")
		}
	}
	for i := 0; i < 3; i++ {
		for j := 0; j < 3; j++ {
			err := dashRepairSequence([2]dashboardMailMap{steps[0][i], steps[1][j]})
			if (err == nil) != (i == 2 || j == 0) {
				t.Fatalf("unexpected progression %d %d %v", i, j, err)
			}
		}
	}
}

func TestDashboardPostfixRepairsOnlyMatchingSQLiteEligibility(t *testing.T) {
	ctx := t.Context()
	paths := [2]string{filepath.Join(t.TempDir(), "main.db"), filepath.Join(t.TempDir(), "auth.db")}
	dbs := [2]*sql.DB{}
	for i, path := range paths {
		db, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		dbs[i] = db
		schema := []string{
			"CREATE TABLE tenants(id INTEGER,status TEXT); CREATE TABLE domains(id INTEGER,tenant_id INTEGER,status TEXT,verified_at TEXT,provisioning_state TEXT); INSERT INTO tenants VALUES(12,'active'); INSERT INTO domains VALUES(4,12,'active','y','ready')",
			"CREATE TABLE tenants(tenant_id INTEGER,status TEXT); CREATE TABLE domains(domain_id INTEGER,tenant_id INTEGER,status TEXT,mail_ready INTEGER); INSERT INTO tenants VALUES(12,'active'); INSERT INTO domains VALUES(4,12,'active',1)",
		}[i]
		if _, err = db.Exec(schema + ";CREATE TABLE mailboxes(address TEXT,tenant_id INTEGER,domain_id INTEGER,status TEXT,send_enabled INTEGER)"); err != nil {
			t.Fatal(err)
		}
		_, addresses := repairTestInput(0)
		tx, err := db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		for a := range addresses {
			if _, err := tx.Exec("INSERT INTO mailboxes VALUES(?,12,4,'active',1)", a); err != nil {
				t.Fatal(err)
			}
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	check := func(want bool) {
		t.Helper()
		_, err := dashMailEligibility(ctx, paths[0], paths[1], repairTestQA)
		if (err == nil) != want {
			t.Fatalf("eligibility %t: %v", want, err)
		}
	}
	check(true)
	for _, step := range []struct {
		db           int
		query, reset string
	}{
		{0, "UPDATE mailboxes SET send_enabled=0 WHERE address='qa@example.test'", "UPDATE mailboxes SET send_enabled=1"},
		{0, "UPDATE domains SET verified_at=NULL", "UPDATE domains SET verified_at='y'"},
		{1, "UPDATE tenants SET status='paused'", "UPDATE tenants SET status='active'"},
		{1, "UPDATE domains SET mail_ready=0", "UPDATE domains SET mail_ready=1"},
		{1, "UPDATE mailboxes SET tenant_id=13 WHERE address='qa@example.test'", "UPDATE mailboxes SET tenant_id=12"},
	} {
		if _, err := dbs[step.db].Exec(step.query); err != nil {
			t.Fatal(err)
		}
		check(false)
		if _, err := dbs[step.db].Exec(step.reset); err != nil {
			t.Fatal(err)
		}
		check(true)
	}
}

func TestDashboardPostfixRealHashMapLookups(t *testing.T) {
	binary, err := exec.LookPath("postmap")
	if err != nil {
		t.Skip("local Postfix postmap not installed")
	}
	for i := 0; i < 2; i++ {
		old, eligible := repairTestInput(i)
		next, approved, err := dashMailCandidate(i, old, repairTestQA, eligible)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), "map")
		if err = os.WriteFile(path, next, 0600); err != nil {
			t.Fatal(err)
		}
		key := "hash:" + path
		if out, err := exec.Command(binary, key).CombinedOutput(); err != nil {
			t.Fatalf("postmap: %v %s", err, out)
		}
		out, err := exec.Command(binary, "-s", key).Output()
		if err != nil {
			t.Fatal(err)
		}
		rows, err := dashMapRows(out)
		if err != nil || dashRowsHash(rows) != approved.AfterRows {
			t.Fatal("real compiled map lookup dump differs", err)
		}
		for _, address := range []string{repairTestQA, "person-01@example.test", dashNegativeAddress} {
			out, err := exec.Command(binary, "-q", address, key).Output()
			if address == dashNegativeAddress {
				if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 1 || len(out) != 0 {
					t.Fatal("negative lookup accepted")
				}
			} else if err != nil || strings.TrimSpace(string(out)) != rows[address] {
				t.Fatal("known lookup failed")
			}
		}
	}
}
