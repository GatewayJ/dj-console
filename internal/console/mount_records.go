package console

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"syscall"
	"time"

	"juicefs-console/internal/deployment"
	"juicefs-console/internal/filesystem"
	"juicefs-console/internal/jfsclient"
	"juicefs-console/internal/storageiam"
)

// Only the Console instance holding console.lock may modify session records.
// A worker has its own secret and lifetime, independent of the Console process.
type mountRecords struct {
	dir  string
	mu   sync.Mutex
	lock *os.File
}

type mountRecord struct {
	Shared                         bool
	Setting                        jfsclient.Setting
	Storage                        deployment.MountStorage
	Access                         storageiam.Access
	Token, ConfigHash, ProfileHash [32]byte
	WorkerKey                      string
}

func openMountRecords(dir string) (*mountRecords, error) {
	lock, err := os.OpenFile(filepath.Join(dir, "console.lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		lock.Close()
		return nil, fmt.Errorf("无法独占挂载会话目录: %w", err)
	}
	return &mountRecords{dir: dir, lock: lock}, nil
}

func (r *mountRecords) close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.lock != nil {
		_ = r.lock.Close()
		r.lock = nil
	}
}

func (r *mountRecords) socket(id string) string   { return filepath.Join(r.dir, "m-"+id) }
func (r *mountRecords) filename(id string) string { return filepath.Join(r.dir, id+".session") }

func (r *mountRecords) write(id string, ciphertext []byte) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.lock == nil {
		return os.ErrClosed
	}
	f, err := os.CreateTemp(r.dir, ".session-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(ciphertext); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err = os.Rename(f.Name(), r.filename(id)); err != nil {
		return err
	}
	return r.syncDir()
}

func (r *mountRecords) remove(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.lock == nil {
		return
	}
	if err := os.Remove(r.filename(id)); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			log.Printf("删除挂载会话记录失败: %v", err)
		}
		return
	}
	if err := r.syncDir(); err != nil {
		log.Printf("保存挂载会话变更失败: %v", err)
	}
}

// A killed worker cannot unlink its Unix socket. Leave live or replaced
// sockets alone, including workers still completing their opening handshake.
func (r *mountRecords) pruneSocket(id string) {
	path := r.socket(id)
	before, err := os.Lstat(path)
	if err != nil || before.Mode()&os.ModeSocket == 0 {
		return
	}
	conn, err := net.DialTimeout("unix", path, 100*time.Millisecond)
	if err == nil {
		conn.Close()
		return
	}
	if !errors.Is(err, syscall.ECONNREFUSED) {
		return
	}
	after, err := os.Lstat(path)
	if err == nil && os.SameFile(before, after) {
		_ = os.Remove(path)
	}
}

func (r *mountRecords) syncDir() error {
	f, err := os.Open(r.dir)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

// Check effective secrets as well as catalog values. Profile.Auth is intentionally
// absent from its JSON representation. Nothing in this digest is sent to clients.
func (s *server) mountProfileHash(p filesystem.Profile) [32]byte {
	ak, sk := p.ObjectCredentials()
	data, _ := json.Marshal([]any{p, p.MetadataPassword(), ak, sk, p.Auth.WriterSecret, s.stateConfig.URL, s.stateConfig.Schema, s.stateConfig.Table})
	return sha256.Sum256(data)
}

func (s *server) saveMount(id string, r mountRecord) error {
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return s.mountFiles.write(id, s.cipher.Seal(nil, nil, data, []byte("djfs-mount/v1/"+id)))
}

func (s *server) restoreMounts(ctx context.Context) error {
	files, err := os.ReadDir(s.mountFiles.dir)
	if err != nil {
		return err
	}
	for _, f := range files {
		// A crash during an atomic save can leave a private temporary file.
		// Without the final rename, no client has received a session ID.
		if strings.HasPrefix(f.Name(), ".session-") && f.Type().IsRegular() {
			if err := os.Remove(filepath.Join(s.mountFiles.dir, f.Name())); err != nil {
				return err
			}
			continue
		}
		if id, ok := strings.CutPrefix(f.Name(), "m-"); ok && jfsclient.ValidMountID(id) && f.Type()&os.ModeSocket != 0 {
			if _, err := os.Lstat(s.mountFiles.filename(id)); errors.Is(err, os.ErrNotExist) {
				s.mountFiles.pruneSocket(id)
			}
			continue
		}
		id, ok := strings.CutSuffix(f.Name(), ".session")
		if !ok || !jfsclient.ValidMountID(id) {
			continue
		}
		if !f.Type().IsRegular() {
			return errors.New("挂载会话记录类型无效")
		}
		data, err := os.ReadFile(s.mountFiles.filename(id))
		if err != nil {
			return err
		}
		raw, err := s.cipher.Open(nil, nil, data, []byte("djfs-mount/v1/"+id))
		var record mountRecord
		if err != nil || json.Unmarshal(raw, &record) != nil || record.WorkerKey == "" {
			// A signing-key change invalidates records encrypted by the old key.
			// The detached worker expires independently if its key is unavailable.
			s.mountFiles.remove(id)
			s.mounts.metrics.finishRecovery(time.Time{})
			continue
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !s.mounts.track() {
			return context.Canceled
		}
		s.mounts.pending.Store(id, record)
		go s.retryMount(id, record)
	}
	return nil
}

func (s *server) retryMount(id string, record mountRecord) {
	defer s.mounts.workers.Done()
	defer s.mounts.pending.Delete(id)
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for s.ctx.Err() == nil {
		if s.restoreMount(s.ctx, id, record) == nil {
			return
		}
		select {
		case <-s.ctx.Done():
			return
		case <-ticker.C:
			s.mounts.metrics.retryRecovery()
		}
	}
}

func (s *server) restoreMount(ctx context.Context, id string, record mountRecord) error {
	s.configGate.RLock()
	defer s.configGate.RUnlock()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	p, err := s.lookup(record.Setting.Name)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	valid := err == nil && record.ProfileHash == s.mountProfileHash(p)
	if valid {
		token, err := s.mountToken(p, record.Setting.UUID)
		if err != nil && !errors.Is(err, errMountTokenRevoked) {
			return err
		}
		binding, err := s.createDefaults.MountStorage(record.Setting.Storage, record.Setting.Bucket, record.Setting.Shards)
		valid = token != "" && err == nil && record.Token == sha256.Sum256([]byte(token)) && reflect.DeepEqual(binding, record.Storage)
	}
	socket := s.mountFiles.socket(id)
	if record.Shared {
		socket = s.runtime.Metadata.Socket
	}
	if !valid {
		// Authentication is revoked even if the old worker cannot be contacted.
		s.mountFiles.remove(id)
		s.mounts.metrics.finishRecovery(time.Time{})
		_ = jfsclient.StopMountWorker(ctx, socket, record.WorkerKey)
		return nil
	}
	worker, err := s.runtime.ReconnectMountWorker(ctx, s.ctx, socket, record.WorkerKey, record.Setting, record.Storage.ClientBucket)
	if errors.Is(err, jfsclient.ErrMountWorkerGone) {
		s.mountFiles.remove(id)
		s.mountFiles.pruneSocket(id)
		s.mounts.metrics.finishRecovery(time.Time{})
		return nil
	}
	if err != nil {
		return fmt.Errorf("无法恢复卷 %s 的工作进程: %w", p.Name, err)
	}
	if !s.mounts.track() {
		worker.Detach()
		return context.Canceled
	}
	m := s.newMountSession(id, worker, record)
	m.metrics.recoveredAt = time.Now().UTC()
	if !s.publishMount(id, m, p) {
		s.mounts.workers.Done()
		if s.ctx.Err() != nil {
			worker.Detach()
			return s.ctx.Err()
		}
		m.close()
		s.mounts.metrics.finishRecovery(time.Time{})
		return nil
	}
	s.mounts.metrics.finishRecovery(m.metrics.recoveredAt)
	s.watchMount(id, m, worker)
	return nil
}
