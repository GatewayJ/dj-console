package jfsclient

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"juicefs-console/internal/filesystem"
)

type ServiceInfo struct{ Kind, Address, Username, Password string }
type localService struct {
	info  ServiceInfo
	stop  context.CancelFunc
	done  chan struct{}
	ready bool
}
type Services struct {
	mu     sync.Mutex
	active map[[2]string]*localService
	wg     sync.WaitGroup
}

func (m *Services) List(volume string) []ServiceInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []ServiceInfo{}
	for key, svc := range m.active {
		if key[0] == volume && svc.ready {
			out = append(out, svc.info)
		}
	}
	return out
}

func (m *Services) Start(ctx, lifetime context.Context, runner *Runner, p filesystem.Profile, kind, dir string) error {
	userVar, passVar := "WEBDAV_USER", "WEBDAV_PASSWORD"
	switch kind {
	case "gateway":
		userVar, passVar = "MINIO_ROOT_USER", "MINIO_ROOT_PASSWORD"
	case "webdav":
	default:
		return errors.New("未知服务")
	}
	commands, err := runner.Commands(ctx)
	if err != nil {
		return err
	}
	included := false
	for _, c := range commands.Commands {
		if c.Name == kind {
			included = c.Included
		}
	}
	if !included {
		return fmt.Errorf("当前 JuiceFS CLI 未编译 %s 功能", kind)
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	addr := listener.Addr().String()
	listener.Close()
	work, err := os.MkdirTemp(dir, kind+"-")
	if err != nil {
		return err
	}
	serviceCtx, cancel := context.WithCancel(lifetime)
	svc := &localService{info: ServiceInfo{Kind: kind, Address: "http://" + addr, Username: "console", Password: rand.Text()}, stop: cancel, done: make(chan struct{})}
	key := [2]string{p.Name, kind}
	args := []string{"--no-agent", kind, "--metrics", "127.0.0.1:0"}
	if p.MountAccess == filesystem.MountReadOnly {
		args = append(args, "--read-only")
	}
	cmd := exec.CommandContext(serviceCtx, runner.CLI, append(args, p.MetaURL, addr)...)
	cmd.Dir = work
	cmd.Env = append(childEnv(p), "HOME="+work, "MINIO_BROWSER=off", "MINIO_CONFIG_DIR="+filepath.Join(work, "minio"), userVar+"="+svc.info.Username, passVar+"="+svc.info.Password)
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = 5 * time.Second

	m.mu.Lock()
	if m.active == nil {
		m.active = make(map[[2]string]*localService)
	}
	if m.active[key] != nil {
		m.mu.Unlock()
		cancel()
		os.RemoveAll(work)
		return errors.New("此卷的服务已启动或正在停止")
	}
	if err = cmd.Start(); err != nil {
		m.mu.Unlock()
		cancel()
		os.RemoveAll(work)
		return err
	}
	m.active[key] = svc
	m.wg.Add(1)
	m.mu.Unlock()
	go func() {
		defer m.wg.Done()
		cmd.Wait()
		cancel()
		os.RemoveAll(work)
		m.mu.Lock()
		delete(m.active, key)
		close(svc.done)
		m.mu.Unlock()
	}()
	probe, cancelProbe := context.WithTimeout(ctx, 18*time.Second)
	defer cancelProbe()
	client := &http.Client{Timeout: time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	ticker := time.NewTicker(150 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-svc.done:
			return fmt.Errorf("%s 启动失败，请检查 CLI 和卷连接", kind)
		case <-probe.Done():
			cancel()
			return fmt.Errorf("%s 启动超时或已取消", kind)
		case <-ticker.C:
			url, method := svc.info.Address+"/", "PROPFIND"
			if kind == "gateway" {
				url = svc.info.Address + "/minio/health/live"
				method = "GET"
			}
			req, err := http.NewRequestWithContext(probe, method, url, nil)
			if err != nil {
				return err
			}
			if kind == "webdav" {
				req.SetBasicAuth(svc.info.Username, svc.info.Password)
				req.Header.Set("Depth", "0")
			}
			res, err := client.Do(req)
			if err != nil {
				continue
			}
			res.Body.Close()
			if res.StatusCode >= 200 && res.StatusCode < 300 {
				m.mu.Lock()
				svc.ready = true
				m.mu.Unlock()
				return nil
			}
		}
	}
}
func (m *Services) Stop(ctx context.Context, volume, kind string) error {
	m.mu.Lock()
	svc := m.active[[2]string{volume, kind}]
	m.mu.Unlock()
	if svc == nil {
		return errors.New("当前卷没有运行这项服务")
	}
	svc.stop()
	select {
	case <-svc.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (m *Services) Wait() { m.wg.Wait() }

// Volumes returns the volume bindings held by live service processes.
func (m *Services) Volumes() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var names []string
	for key := range m.active {
		names = append(names, key[0])
	}
	return names
}
