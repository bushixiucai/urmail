package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"

	"github.com/bushixiucai/urmail/internal/dovecotauth"
	"github.com/bushixiucai/urmail/internal/mail/validation"
)

const (
	dashPostfixName     = "urmail-postfix-1"
	dashPostfixConfig   = "/srv/urmail/config/postfix"
	dashPostfixRoot     = "/home/user-data/config/postfix"
	dashAuthSnapshot    = "/home/user-data/dovecot-auth/dovecot-auth.db"
	dashIsolatedFile    = "/root/.urmail-qa-isolated-creds-20261202.env"
	dashNegativeAddress = "urmail-release-nonexistent@invalid.invalid"
)

var dashMapFiles = [2]string{"virtual_mailbox.map", "sender_login.map"}

type dashboardMailRepairPlan struct {
	MapDirID    dashboardFileID         `json:"maps_dir_id"`
	ContainerID string                  `json:"container_id"`
	AddressSHA  string                  `json:"isolated_address_sha256"`
	EligibleSHA string                  `json:"eligible_sha256"`
	Maps        [2]dashboardMailMapPlan `json:"maps"`
}

type dashboardMailMapPlan struct {
	BeforeSource string `json:"before_source_sha256"`
	AfterSource  string `json:"after_source_sha256"`
	BeforeDB     string `json:"before_db_sha256"`
	BeforeRows   string `json:"before_rows_sha256"`
	AfterRows    string `json:"after_rows_sha256"`
}

type dashboardMailMap struct {
	source, db, nextSource []byte
	dump                   map[string]string
	sourceDone, dbDone     bool
}

func dashRowsHash(rows map[string]string) string {
	// JSON encoding sorts string keys and escapes separators.
	raw, _ := json.Marshal(rows)
	return dashboardDigest(raw)
}

func dashIsolatedAddress() (string, error) {
	f, err := openPreflightFile(dashIsolatedFile)
	if err != nil {
		return "", errors.New("isolated mailbox settings unavailable")
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", errors.New("cannot inspect isolated mailbox settings")
	}
	owner, owned := info.Sys().(*syscall.Stat_t)
	if !owned || owner.Uid != 0 || info.Size() > 16384 || info.Mode().Perm()&0077 != 0 {
		return "", errors.New("invalid isolated mailbox settings")
	}
	address := ""
	scan := bufio.NewScanner(f)
	for scan.Scan() {
		name, value, ok := strings.Cut(strings.TrimSpace(scan.Text()), "=")
		if !ok || name != "QA_MBOX_EMAIL" {
			continue
		}
		if len(value) >= 2 && (value[0] == '\'' || value[0] == '"') && value[0] == value[len(value)-1] {
			value = value[1 : len(value)-1]
		}
		if address != "" || !validation.IsValidEmail(value) || value != strings.ToLower(value) || value == dashNegativeAddress {
			return "", errors.New("invalid isolated mailbox identity")
		}
		address = value
	}
	if err := scan.Err(); err != nil || address == "" {
		return "", errors.New("isolated mailbox identity unavailable")
	}
	return address, nil
}

func dashEligible(ctx context.Context, path, query string, args ...any) (map[string]string, error) {
	db, err := openBackupLedgerReadOnly(path)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, errors.New("unable to read mail eligibility")
	}
	defer rows.Close()
	result := map[string]string{}
	for rows.Next() {
		var address string
		var tenant, domain int64
		if err := rows.Scan(&address, &tenant, &domain); err != nil || tenant <= 0 || domain <= 0 || !validation.IsValidEmail(address) || address != strings.ToLower(address) || result[address] != "" {
			return nil, errors.New("invalid or duplicate eligible mailbox")
		}
		result[address] = fmt.Sprintf("%d/%d", tenant, domain)
	}
	return result, rows.Err()
}

func dashMailEligibility(ctx context.Context, primaryPath, snapshotPath, qa string) (map[string]string, error) {
	const primary = `SELECT m.address,m.tenant_id,m.domain_id FROM mailboxes m
JOIN tenants t ON t.id=m.tenant_id JOIN domains d ON d.id=m.domain_id AND d.tenant_id=m.tenant_id
WHERE m.status='active' AND t.status='active' AND d.status='active' AND d.verified_at IS NOT NULL AND d.provisioning_state='ready' AND (m.address <> ? OR m.send_enabled=1)`
	const snapshot = "SELECT m.address,m.tenant_id,m.domain_id FROM mailboxes m WHERE m.status='active' AND " + dovecotauth.ReadyJoin
	mailboxes, err := dashEligible(ctx, primaryPath, primary, qa)
	if err != nil {
		return nil, err
	}
	auth, err := dashEligible(ctx, snapshotPath, snapshot)
	if err != nil {
		return nil, err
	}
	if !maps.Equal(mailboxes, auth) || len(mailboxes) != 47 || mailboxes[qa] == "" || mailboxes[dashNegativeAddress] != "" {
		return nil, errors.New("authoritative and authentication-snapshot mailbox eligibility does not match this repair")
	}
	return mailboxes, nil
}

func dashMapRows(raw []byte) (map[string]string, error) {
	rows := map[string]string{}
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.TrimSpace(line) == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if strings.TrimLeft(line, " \t") != line || len(fields) < 2 || rows[fields[0]] != "" || !validation.IsValidEmail(fields[0]) || strings.ToLower(fields[0]) != fields[0] {
			return nil, errors.New("unexpected Postfix map row")
		}
		// Lists of authorized senders may contain whitespace. Preserve every
		// token and its order across the source and postmap enumeration.
		rows[fields[0]] = strings.Join(fields[1:], " ")
	}
	return rows, nil
}

func dashMailCandidate(index int, old []byte, qa string, eligible map[string]string) ([]byte, dashboardMailMapPlan, error) {
	var p dashboardMailMapPlan
	before, err := dashMapRows(old)
	if err != nil {
		return nil, p, err
	}
	if len(old) == 0 || old[len(old)-1] != '\n' || eligible[qa] == "" || before[qa] != "" || before[dashNegativeAddress] != "" {
		return nil, p, errors.New("unexpected baseline or isolated mailbox already present")
	}
	want := "1"
	if index == 1 {
		want = qa
	}
	for address := range eligible {
		if address == qa {
			continue
		}
		rhs := "1"
		if index == 1 {
			rhs = address
		}
		if before[address] != rhs {
			return nil, p, errors.New("another eligible mailbox or authorization differs")
		}
	}
	extras := 0
	for key, value := range before {
		if eligible[key] == "" {
			if index != 1 || key == value {
				return nil, p, errors.New("unexpected additional mailbox or sender identity")
			}
			extras++
		}
	}
	if (index != 0 && index != 1) || (index == 1 && extras != 2) {
		return nil, p, errors.New("existing sender grants differ from the approved scope")
	}
	next := append(bytes.Clone(old), []byte(qa+" "+want+"\n")...)
	p.BeforeSource, p.AfterSource = dashboardDigest(old), dashboardDigest(next)
	p.BeforeRows = dashRowsHash(before)
	before[qa] = want
	p.AfterRows = dashRowsHash(before)
	return next, p, nil
}

// The running Postfix must use these directory mounts. A one-file bind would
// retain the old inode after rename, so reject it before changing any files.
func dashPostfixIdentity(ctx context.Context) (string, error) {
	if runtime.GOOS != "linux" || os.Geteuid() != 0 {
		return "", errors.New("mail map repair requires the approved Linux host")
	}
	host, err := dashCommand(ctx, nil, "/usr/bin/hostname", "-f")
	if err != nil || strings.TrimSpace(string(host)) != dashHost {
		return "", errors.New("mail map repair host mismatch")
	}
	const fields = "{{.Id}} {{.State.Pid}} {{.State.Running}} {{index .Config.Labels \"com.docker.compose.project\"}} {{index .Config.Labels \"com.docker.compose.service\"}}"
	out, err := dashDocker(ctx, nil, "inspect", "--type", "container", "--format", fields, dashPostfixName)
	if err != nil {
		return "", err
	}
	f := strings.Fields(string(out))
	if len(f) != 5 || !dashboardSHA(f[0]) || f[2] != "true" || f[3] != "urmail" || f[4] != "postfix" {
		return "", errors.New("Postfix container identity mismatch")
	}
	pid, err := strconv.Atoi(f[1])
	if err != nil || pid <= 1 {
		return "", errors.New("invalid Postfix process identity")
	}
	mounts, err := dashDocker(ctx, nil, "inspect", "--format", "{{json .Mounts}}", f[0])
	if err != nil {
		return "", err
	}
	var volumes []struct{ Destination string }
	if err := json.Unmarshal(mounts, &volumes); err != nil {
		return "", err
	}
	for i, name := range dashMapFiles {
		inner := dashPostfixConfig + "/urmail/" + name
		param := [2]string{"virtual_mailbox_maps", "smtpd_sender_login_maps"}[i]
		value, err := dashDocker(ctx, nil, "exec", f[0], "/usr/sbin/postconf", "-c", dashPostfixConfig, "-h", param)
		if err != nil || strings.TrimSpace(string(value)) != "hash:"+inner {
			return "", errors.New("live Postfix map setting differs")
		}
		for _, suffix := range []string{"", ".db"} {
			for _, v := range volumes {
				if v.Destination == inner+suffix {
					return "", errors.New("individual Postfix file bind cannot be replaced atomically")
				}
			}
			a, errA := os.Stat(dashPostfixRoot + "/urmail/" + name + suffix)
			b, errB := os.Stat(filepath.Join("/proc", f[1], "root", inner+suffix))
			if errA != nil || errB != nil || !os.SameFile(a, b) {
				return "", errors.New("Postfix map inode differs between host and container")
			}
		}
	}
	return f[0], nil
}

func dashNowMap(ctx context.Context, id, name string) (dashboardMailMap, error) {
	var m dashboardMailMap
	source := dashPostfixRoot + "/urmail/" + name
	var err error
	m.source, _, err = dashboardFile(source)
	if err != nil {
		return m, err
	}
	m.db, _, err = dashboardFile(source + ".db")
	if err != nil {
		return m, err
	}
	out, err := dashDocker(ctx, nil, "exec", id, "/usr/sbin/postmap", "-c", dashPostfixConfig, "-s", "hash:"+dashPostfixConfig+"/urmail/"+name)
	if err != nil {
		return m, err
	}
	m.dump, err = dashMapRows(out)
	return m, err
}

func dashClassifyMap(i int, current *dashboardMailMap, qa string, eligible map[string]string, signed *dashboardMailMapPlan) (dashboardMailMapPlan, error) {
	old := current.source
	if signed != nil && dashboardDigest(old) == signed.AfterSource {
		value := "1"
		if i == 1 {
			value = qa
		}
		suffix := []byte(qa + " " + value + "\n")
		if !bytes.HasSuffix(old, suffix) {
			return dashboardMailMapPlan{}, errors.New("candidate source has no approved isolated entry")
		}
		current.sourceDone = true
		old = old[:len(old)-len(suffix)]
	}
	next, p, err := dashMailCandidate(i, old, qa, eligible)
	if err != nil {
		return p, err
	}
	current.nextSource = next
	if signed == nil {
		p.BeforeDB = dashboardDigest(current.db)
	} else {
		p.BeforeDB = signed.BeforeDB
		if !dashboardSHA(p.BeforeDB) || *signed != p {
			return p, errors.New("Postfix source or approved map identity changed")
		}
	}
	switch dashRowsHash(current.dump) {
	case p.BeforeRows:
		if dashboardDigest(current.db) != p.BeforeDB {
			return p, errors.New("original Postfix database bytes changed")
		}
	case p.AfterRows:
		if signed == nil || !current.sourceDone {
			return p, errors.New("Postfix database advanced without its approved source")
		}
		current.dbDone = true
	default:
		return p, errors.New("Postfix database includes other changes")
	}
	return p, nil
}

func dashRepairSequence(state [2]dashboardMailMap) error {
	seenPending := false
	for _, m := range state {
		for _, done := range []bool{m.sourceDone, m.dbDone} {
			if done && seenPending {
				return errors.New("Postfix state does not match an allowed forward repair step")
			}
			if !done {
				seenPending = true
			}
		}
	}
	return nil
}

func inspectDashboardMailRepair(ctx context.Context, signed *dashboardMailRepairPlan) (dashboardMailRepairPlan, [2]dashboardMailMap, error) {
	var p dashboardMailRepairPlan
	var state [2]dashboardMailMap
	var err error
	p.ContainerID, err = dashPostfixIdentity(ctx)
	if err != nil {
		return p, state, err
	}
	p.MapDirID, err = dashMatchMountDir(ctx, p.ContainerID, dashPostfixConfig+"/urmail", dashPostfixRoot+"/urmail")
	if err != nil {
		return p, state, err
	}
	if err := dashStageDevice(p.MapDirID); err != nil {
		return p, state, err
	}
	qa, err := dashIsolatedAddress()
	if err != nil {
		return p, state, err
	}
	eligible, err := dashMailEligibility(ctx, dashDB, dashAuthSnapshot, qa)
	if err != nil {
		return p, state, err
	}
	p.AddressSHA, p.EligibleSHA = dashboardDigest([]byte(qa)), dashRowsHash(eligible)
	if signed != nil && (p.MapDirID != signed.MapDirID || p.ContainerID != signed.ContainerID || p.AddressSHA != signed.AddressSHA || p.EligibleSHA != signed.EligibleSHA) {
		return p, state, errors.New("Postfix repair host, identity or eligibility drifted")
	}
	for i, name := range dashMapFiles {
		state[i], err = dashNowMap(ctx, p.ContainerID, name)
		if err != nil {
			return p, state, err
		}
		var want *dashboardMailMapPlan
		if signed != nil {
			want = &signed.Maps[i]
		}
		p.Maps[i], err = dashClassifyMap(i, &state[i], qa, eligible, want)
		if err != nil {
			return p, state, err
		}
	}
	return p, state, dashRepairSequence(state)
}

func prepareDashboardMailRepair(ctx context.Context) (dashboardMailRepairPlan, error) {
	p, _, err := inspectDashboardMailRepair(ctx, nil)
	return p, err
}

// postmap embeds Berkeley DB file identity, so recompilation need not be
// byte-identical. Bind the original bytes and both complete lookup tables.
// Files are compiled in a private directory inside the pinned Postfix image.
func compileDashboardMailMap(ctx context.Context, id string, source []byte, want string) ([]byte, error) {
	const script = `set -eu
umask 077
d=$(mktemp -d /tmp/urmail-dashboard-postmap.XXXXXXXXXX)
trap 'rm -rf -- "$d"' EXIT
cat > "$d/map"
p=/usr/sbin/postmap
c=/srv/urmail/config/postfix
"$p" -c "$c" "hash:$d/map"
"$p" -c "$c" -s "hash:$d/map" > "$d/rows"
rc=0
"$p" -c "$c" -q urmail-release-nonexistent@invalid.invalid "hash:$d/map" > "$d/negative" || rc=$?
[ "$rc" -eq 1 ] && [ ! -s "$d/negative" ] || exit 1
wc -c < "$d/rows"
cat "$d/rows" "$d/map.db"`
	raw, err := dashDocker(ctx, source, "exec", "-i", id, "/bin/sh", "-c", script)
	if err != nil {
		return nil, err
	}
	header, data, ok := bytes.Cut(raw, []byte("\n"))
	n, err := strconv.Atoi(strings.TrimSpace(string(header)))
	if !ok || err != nil || n <= 0 || n >= len(data) || len(data) > 2<<20 {
		return nil, errors.New("invalid Postfix compiler output")
	}
	rows, err := dashMapRows(data[:n])
	if err != nil || dashRowsHash(rows) != want {
		return nil, errors.New("compiled Postfix map differs from all approved lookups")
	}
	return data[n:], nil
}

func applyDashboardMailRepair(ctx context.Context, plan dashboardMailRepairPlan) error {
	_, state, err := inspectDashboardMailRepair(ctx, &plan)
	if err != nil {
		return err
	}
	// Finish compilation and validate both maps before the first rename.
	var compiled [2][]byte
	for i, m := range state {
		if !m.dbDone {
			compiled[i], err = compileDashboardMailMap(ctx, plan.ContainerID, m.nextSource, plan.Maps[i].AfterRows)
			if err != nil {
				return err
			}
		}
	}
	for i, name := range dashMapFiles {
		path := dashPostfixRoot + "/urmail/" + name
		for _, database := range []bool{false, true} {
			_, current, err := inspectDashboardMailRepair(ctx, &plan)
			if err != nil {
				return err
			}
			if database {
				if !current[i].dbDone {
					if len(compiled[i]) == 0 {
						return errors.New("previously completed Postfix map regressed")
					}
					if err := dashPublishProduction(path+".db", plan.Maps[i].BeforeDB, compiled[i], plan.MapDirID); err != nil {
						return err
					}
				}
			} else if !current[i].sourceDone {
				if err := dashPublishProduction(path, plan.Maps[i].BeforeSource, state[i].nextSource, plan.MapDirID); err != nil {
					return err
				}
			}
		}
	}
	if err := verifyDashboardMailRepair(ctx, plan); err != nil {
		return err
	}
	// Retrying the same signed plan also covers a failure immediately before
	// reload. The targeted command signals the existing master in place.
	if _, err := dashDocker(ctx, nil, "exec", plan.ContainerID, "/usr/sbin/postfix", "-c", dashPostfixConfig, "reload"); err != nil {
		return err
	}
	return verifyDashboardMailRepair(ctx, plan)
}

func verifyDashboardMailRepair(ctx context.Context, plan dashboardMailRepairPlan) error {
	_, state, err := inspectDashboardMailRepair(ctx, &plan)
	if err != nil {
		return err
	}
	for _, m := range state {
		if !m.sourceDone || !m.dbDone {
			return errors.New("Postfix mail map repair is incomplete")
		}
	}
	return nil
}
