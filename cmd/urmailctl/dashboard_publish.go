package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

type dashboardFileID struct {
	Device uint64 `json:"dev"`
	Inode  uint64 `json:"ino"`
}

func dashFileID(info os.FileInfo) dashboardFileID {
	s := info.Sys().(*syscall.Stat_t)
	return dashboardFileID{uint64(s.Dev), uint64(s.Ino)}
}
func dashOpenAt(dir *os.File, name string, flags int, mode uint32) (*os.File, error) {
	if name == "" || name == "." || name == ".." || filepath.Base(name) != name {
		return nil, errors.New("invalid deployment filename")
	}
	fd, err := unix.Openat(int(dir.Fd()), name, flags|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, mode)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), name), nil
}
func dashOpenDirectory(path string) (*os.File, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, errors.New("noncanonical deployment directory")
	}
	dir, err := os.Open("/")
	if err != nil {
		return nil, err
	}
	if path == "/" {
		return dir, nil
	}
	for _, part := range strings.Split(path[1:], "/") {
		next, err := dashOpenAt(dir, part, unix.O_RDONLY|unix.O_DIRECTORY, 0)
		_ = dir.Close()
		if err != nil {
			return nil, err
		}
		dir = next
	}
	return dir, nil
}
func dashDirectoryID(path string) (dashboardFileID, error) {
	dir, err := dashOpenDirectory(path)
	if err != nil {
		return dashboardFileID{}, err
	}
	defer dir.Close()
	fi, err := dir.Stat()
	if err != nil {
		return dashboardFileID{}, err
	}
	return dashFileID(fi), nil
}
func dashMountFileID(ctx context.Context, id, path string) (dashboardFileID, error) {
	if !dashboardSHA(id) || !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return dashboardFileID{}, errors.New("invalid mount identity request")
	}
	out, err := dashDocker(ctx, nil, "inspect", "--format", "{{.State.Pid}}", id)
	if err != nil {
		return dashboardFileID{}, err
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil || pid <= 1 {
		return dashboardFileID{}, errors.New("running container mount unavailable")
	}
	fi, err := os.Stat(filepath.Join("/proc", strconv.Itoa(pid), "root", path))
	if err != nil {
		return dashboardFileID{}, err
	}
	return dashFileID(fi), nil
}
func dashMatchMountDir(ctx context.Context, id, inner, host string) (dashboardFileID, error) {
	expected, err := dashMountFileID(ctx, id, inner)
	if err != nil {
		return dashboardFileID{}, err
	}
	actual, err := dashDirectoryID(host)
	if err != nil || expected != actual {
		return dashboardFileID{}, errors.New("host directory differs from running container mount")
	}
	return actual, nil
}
func dashReadAt(dir *os.File, name string) ([]byte, os.FileInfo, error) {
	f, err := dashOpenAt(dir, name, unix.O_RDONLY, 0)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	return dashReadDescriptor(f)
}
func dashReadDescriptor(f *os.File) ([]byte, os.FileInfo, error) {
	fi, err := f.Stat()
	const limit = 2 << 20
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > limit {
		return nil, nil, errors.New("unexpected deployment file type or size")
	}
	buf, err := io.ReadAll(io.NewSectionReader(f, 0, limit+1))
	if err != nil || int64(len(buf)) != fi.Size() {
		return nil, nil, errors.New("deployment file changed during read")
	}
	return buf, fi, nil
}
func dashPrivateDir(dir *os.File, uid uint32) error {
	s, err := dir.Stat()
	if err != nil {
		return err
	}
	if !s.IsDir() || s.Mode().Perm() != 0700 || s.Sys().(*syscall.Stat_t).Uid != uid {
		return errors.New("deployment staging requires a private owned directory")
	}
	return nil
}
func dashTargetDir(path string, approved dashboardFileID) (*os.File, error) {
	dir, err := dashOpenDirectory(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	fi, err := dir.Stat()
	if err != nil || approved.Inode == 0 || dashFileID(fi) != approved {
		_ = dir.Close()
		return nil, errors.New("deployment directory identity changed")
	}
	return dir, nil
}

// All staging names live in an already pinned private directory, inaccessible
// to the service UID. Publication moves the open file into the verified parent.
func dashPublish(path, oldHash string, data []byte, expected dashboardFileID, private *os.File, links uint64, oldID dashboardFileID) error {
	if err := dashPrivateDir(private, uint32(os.Geteuid())); err != nil {
		return err
	}
	dir, err := dashTargetDir(path, expected)
	if err != nil {
		return err
	}
	defer dir.Close()
	base := filepath.Base(path)
	old, fi, err := dashReadAt(dir, base)
	if err != nil {
		return err
	}
	st := fi.Sys().(*syscall.Stat_t)
	if dashboardDigest(old) != oldHash || uint64(st.Nlink) != links || (oldID.Inode != 0 && dashFileID(fi) != oldID) {
		return errors.New("original deployment file hash or link count changed")
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	name := fmt.Sprintf(".dashboard-publish-%x", nonce)
	tmp, err := dashOpenAt(private, name, unix.O_RDWR|unix.O_CREAT|unix.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer tmp.Close()
	// This directory is private to the operation user. Remove only our own inode.
	defer func() {
		s, e := tmp.Stat()
		_, live, e2 := dashReadAt(private, name)
		if e == nil && e2 == nil && os.SameFile(s, live) {
			_ = unix.Unlinkat(int(private.Fd()), name, 0)
		}
	}()
	if n, err := tmp.Write(data); err != nil || n != len(data) {
		return errors.New("could not stage complete deployment file")
	}
	if err := tmp.Chown(int(st.Uid), int(st.Gid)); err != nil {
		return err
	}
	if err := tmp.Chmod(fi.Mode().Perm()); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	staged, si, err := dashReadDescriptor(tmp)
	if err != nil || !bytes.Equal(staged, data) {
		return errors.New("staged deployment file changed")
	}
	known, err := dashDirectoryID(filepath.Dir(path))
	current, ci, ce := dashReadAt(dir, base)
	if err != nil || known != expected || ce != nil || !os.SameFile(fi, ci) || !bytes.Equal(current, old) {
		return errors.New("deployment input changed before publication")
	}
	if err := unix.Renameat(int(private.Fd()), name, int(dir.Fd()), base); err != nil {
		return err
	}
	if err := dir.Sync(); err != nil {
		return err
	}
	if err := private.Sync(); err != nil {
		return err
	}
	out, after, err := dashReadAt(dir, base)
	known, e := dashDirectoryID(filepath.Dir(path))
	if err != nil || e != nil || known != expected || !os.SameFile(si, after) || !bytes.Equal(out, data) {
		return errors.New("published deployment file changed")
	}
	return nil
}

func dashPrivateStage() (*os.File, error) {
	dir, err := dashOpenDirectory(backupMaintenanceRoot)
	if err != nil {
		return nil, err
	}
	if err := dashPrivateDir(dir, 0); err != nil {
		_ = dir.Close()
		return nil, err
	}
	return dir, nil
}
func dashPublishProduction(path, before string, after []byte, expected dashboardFileID) error {
	stage, err := dashPrivateStage()
	if err != nil {
		return err
	}
	defer stage.Close()
	return dashPublish(path, before, after, expected, stage, 1, dashboardFileID{})
}

const dashStartupConfig = "/etc/caddy/Caddyfile"

func dashCaddyStartup(ctx context.Context, p dashboardCutoverPlan) (dashboardFileID, error) {
	id := p.Containers[dashCaddy].ID
	// Pin both views. Only a container restart can legitimately make the
	// startup bind follow the newly published host file inode.
	const mount = `{{range .Mounts}}{{if eq .Destination "/etc/caddy/Caddyfile"}}{{.Type}} {{.Source}} {{.RW}}{{end}}{{end}}`
	if err := dashDockerValue(ctx, "bind "+dashProxy+" false", "inspect", "--format", mount, id); err != nil {
		return dashboardFileID{}, err
	}
	return dashMountFileID(ctx, id, dashStartupConfig)
}
func dashAnchorNames(p dashboardCutoverPlan) (string, string) {
	base := fmt.Sprintf("dashboard-startup-%d-%d-%s", p.StartupID.Device, p.StartupID.Inode, p.CaddyBefore)
	return base + ".inode", base + ".baseline"
}

// Pin the old read-only file bind on this filesystem before publishing the
// new host file. Its private recovery copy authenticates a short mirror write.
func dashAnchorCaddy(dir, private *os.File, p dashboardCutoverPlan) error {
	name, baseline := dashAnchorNames(p)
	raw, fi, err := dashReadAt(dir, filepath.Base(dashProxy))
	if err != nil {
		return err
	}
	if dashFileID(fi) != p.StartupID || dashboardDigest(raw) != p.CaddyBefore {
		return errors.New("startup bind is not the approved baseline inode")
	}
	if err := unix.Linkat(int(dir.Fd()), filepath.Base(dashProxy), int(private.Fd()), name, 0); err != nil && !errors.Is(err, unix.EEXIST) {
		return err
	}
	linked, li, err := dashReadAt(private, name)
	if err != nil || !os.SameFile(fi, li) || uint64(li.Sys().(*syscall.Stat_t).Nlink) != 2 || !bytes.Equal(raw, linked) {
		return errors.New("cannot pin the approved startup file")
	}
	_, _, err = dashReadAt(private, baseline)
	if errors.Is(err, unix.ENOENT) {
		// Use a private temporary file so interruption cannot publish a short copy.
		var nonce [16]byte
		if _, err := rand.Read(nonce[:]); err != nil {
			return err
		}
		tmpName := fmt.Sprintf(".dashboard-baseline-%x", nonce)
		tmp, err := dashOpenAt(private, tmpName, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL, 0600)
		if err != nil {
			return err
		}
		defer tmp.Close()
		defer unix.Unlinkat(int(private.Fd()), tmpName, 0)
		if n, err := tmp.Write(raw); err != nil || n != len(raw) {
			return errors.New("cannot save startup baseline")
		}
		if err := tmp.Sync(); err != nil {
			return err
		}
		if err := unix.Linkat(int(private.Fd()), tmpName, int(private.Fd()), baseline, 0); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	copy, _, err := dashReadAt(private, baseline)
	if err != nil || dashboardDigest(copy) != p.CaddyBefore {
		return errors.New("saved startup baseline differs")
	}
	return private.Sync()
}

func dashPartialMirror(current, old, next []byte) bool {
	// A short pwrite from offset zero can only replace a leading prefix.
	// Truncation happens after that write; a longer old suffix can still exist.
	common := 0
	for common < len(current) && common < len(next) && current[common] == next[common] {
		common++
	}
	if common > len(old) {
		return len(current) == common
	}
	return len(current) == len(old) && bytes.Equal(current[common:], old[common:])
}

func dashMirrorCaddy(private *os.File, p dashboardCutoverPlan, live dashboardFileID, next []byte) error {
	name, baseline := dashAnchorNames(p)
	f, err := dashOpenAt(private, name, unix.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	current, fi, err := dashReadDescriptor(f)
	if err != nil || live != p.StartupID || dashFileID(fi) != live || uint64(fi.Sys().(*syscall.Stat_t).Nlink) != 1 {
		return errors.New("refusing to mirror an unexpected startup inode")
	}
	old, _, err := dashReadAt(private, baseline)
	if err != nil || dashboardDigest(old) != p.CaddyBefore || dashboardDigest(next) != p.CaddyAfter {
		return errors.New("startup recovery baseline or candidate differs")
	}
	if !bytes.Equal(current, next) {
		if !dashPartialMirror(current, old, next) {
			return errors.New("startup bind changed outside this release")
		}
		if n, err := f.WriteAt(next, 0); err != nil || n != len(next) {
			return errors.New("short write to pinned startup inode")
		}
		if err := f.Truncate(int64(len(next))); err != nil {
			return err
		}
	}
	if err := f.Sync(); err != nil {
		return err
	}
	out, _, err := dashReadDescriptor(f)
	if err != nil || !bytes.Equal(out, next) {
		return errors.New("startup mirror verification failed")
	}
	return nil
}
func persistDashboardProxy(ctx context.Context, p dashboardCutoverPlan, after []byte) error {
	live, err := dashCaddyStartup(ctx, p)
	if err != nil || live != p.StartupID {
		return errors.New("approved startup mount changed before Caddy publication")
	}
	dir, err := dashTargetDir(dashProxy, p.ProxyDirID)
	if err != nil {
		return err
	}
	defer dir.Close()
	private, err := dashPrivateStage()
	if err != nil {
		return err
	}
	defer private.Close()
	if err := dashAnchorCaddy(dir, private, p); err != nil {
		return err
	}
	return dashPublish(dashProxy, p.CaddyBefore, after, p.ProxyDirID, private, 2, p.StartupID)
}
func syncDashboardStartup(ctx context.Context, p dashboardCutoverPlan) error {
	if _, err := dashMatchMountDir(ctx, p.Containers[dashCaddy].ID, filepath.Dir(dashMount), filepath.Dir(dashProxy)); err != nil {
		return err
	}
	dir, err := dashTargetDir(dashProxy, p.ProxyDirID)
	if err != nil {
		return err
	}
	defer dir.Close()
	next, fi, err := dashReadAt(dir, filepath.Base(dashProxy))
	if err != nil || dashboardDigest(next) != p.CaddyAfter {
		return errors.New("published Caddy candidate differs")
	}
	live, err := dashCaddyStartup(ctx, p)
	if err != nil {
		return err
	}
	if live != p.StartupID && live != dashFileID(fi) {
		return errors.New("startup mount does not refer to either approved Caddy inode")
	}
	if err := dashDockerValue(ctx, p.CaddyAfter+"  "+dashStartupConfig, "exec", p.Containers[dashCaddy].ID, "sha256sum", dashStartupConfig); err == nil {
		return nil
	}
	if live != dashFileID(fi) {
		private, err := dashPrivateStage()
		if err != nil {
			return err
		}
		defer private.Close()
		if err := dashMirrorCaddy(private, p, live, next); err != nil {
			return err
		}
	}
	return dashDockerValue(ctx, p.CaddyAfter+"  "+dashStartupConfig, "exec", p.Containers[dashCaddy].ID, "sha256sum", dashStartupConfig)
}

func dashStageDevice(dirs ...dashboardFileID) error {
	stage, err := dashPrivateStage()
	if err != nil {
		return err
	}
	defer stage.Close()
	fi, err := stage.Stat()
	if err != nil {
		return err
	}
	for _, d := range dirs {
		if d.Device != dashFileID(fi).Device {
			return errors.New("private staging and deployment directories must share a filesystem")
		}
	}
	return nil
}

// Recovery links outlive a failed attempt. After verification, unlink only the
// approved objects in the private directory, including after a partial cleanup.
func finishDashboardStartup(p dashboardCutoverPlan) error {
	private, err := dashPrivateStage()
	if err != nil {
		return err
	}
	defer private.Close()
	name, baseline := dashAnchorNames(p)
	for _, item := range []string{name, baseline} {
		raw, fi, err := dashReadAt(private, item)
		if errors.Is(err, unix.ENOENT) {
			continue
		}
		if err != nil {
			return err
		}
		hash := dashboardDigest(raw)
		if item == name {
			if dashFileID(fi) != p.StartupID || (hash != p.CaddyBefore && hash != p.CaddyAfter) {
				return errors.New("startup recovery link changed before cleanup")
			}
		} else if hash != p.CaddyBefore || fi.Sys().(*syscall.Stat_t).Uid != 0 || fi.Mode().Perm() != 0600 {
			return errors.New("startup baseline changed before cleanup")
		}
		if err := unix.Unlinkat(int(private.Fd()), item, 0); err != nil {
			return err
		}
	}
	return private.Sync()
}
