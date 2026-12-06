package console

import (
	"context"
	"crypto/cipher"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"juicefs-console/internal/deployment"
	"juicefs-console/internal/filesystem"
	"juicefs-console/internal/jfsclient"
	"juicefs-console/internal/postgres/statestore"
)

type server struct {
	configGate     sync.RWMutex
	configPath     string
	activeRevision string
	trustedConfig  deployment.Config

	createDefaults  deployment.Defaults
	store           *statestore.Store
	stateConfig     statestore.Config
	recovering      map[string]bool
	transfers       chan struct{}
	workers         sync.WaitGroup
	mu              sync.Mutex
	records         statestore.Catalog
	jobList         []job
	samples         map[string][][4]int64
	loadedBackups   map[string]recoverySource
	cipher          cipher.AEAD
	admin           string
	passwordHash    [32]byte
	sessions        map[[32]byte]time.Time
	dir, prometheus string
	services        jfsclient.Services
	runtime         *jfsclient.Runner
	profiles        map[string]filesystem.Profile
	ctx             context.Context
}

func Serve() error {
	importDir := flag.String("import-state", "", "import legacy volume registrations into an empty catalog and exit")
	listen := flag.String("listen", "127.0.0.1:19120", "HTTP listen address")
	cli := flag.String("juicefs", "juicefs", "JuiceFS Community CLI path")
	config := flag.String("config", "console.json", "deployment configuration file")
	cert := flag.String("tls-cert", "", "TLS certificate")
	key := flag.String("tls-key", "", "TLS private key")
	prom := flag.String("prometheus", "", "Prometheus base URL for JuiceFS client metrics")
	flag.Parse()
	if *prom != "" {
		u, e := url.Parse(*prom)
		if e != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || (u.Scheme != "http" && u.Scheme != "https") {
			return errors.New("Prometheus 服务地址无效")
		}
	}
	host, _, err := net.SplitHostPort(*listen)
	if err != nil {
		return err
	}
	if (*cert == "") != (*key == "") {
		return errors.New("请同时指定证书和私钥")
	}
	if *cert == "" && host != "localhost" && !net.ParseIP(host).IsLoopback() {
		return errors.New("对外监听需要 TLS 证书，反向代理可以连接本机监听地址")
	}
	base, err := os.MkdirTemp("", "juicefs-console-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(base)
	bin, err := exec.LookPath(*cli)
	if err != nil {
		return fmt.Errorf("请安装 JuiceFS CLI 或使用 -juicefs 指定路径: %w", err)
	}
	bin, err = filepath.Abs(bin)
	if err != nil {
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	s := server{dir: base, runtime: jfsclient.NewRunner(bin, self, filepath.Join(base, "sdk-cache")), prometheus: *prom, ctx: ctx, transfers: make(chan struct{}, 4)}
	if err = s.configure(*config); err != nil {
		return err
	}
	s.store, err = statestore.Open(ctx, s.stateConfig)
	if err != nil {
		return err
	}
	defer func() { s.store.Close() }()
	if *importDir != "" {
		if _, err = s.credentialCipher(); err != nil {
			return err
		}
		return s.store.Import(ctx, *importDir)
	}
	if err = s.loadRecords(ctx); err != nil {
		return err
	}
	site := &http.Server{Addr: *listen, Handler: s.routes(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second, IdleTimeout: 90 * time.Second}
	s.workers.Add(1)
	go func() { defer s.workers.Done(); s.monitor() }()
	stopped := make(chan struct{})
	storeFailure := make(chan error, 1)
	s.workers.Add(1)
	go func() {
		defer s.workers.Done()
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.configGate.RLock()
				err := s.store.Ping(ctx)
				s.configGate.RUnlock()
				if err != nil && ctx.Err() == nil {
					storeFailure <- errors.New("Console 状态数据库会话已中断，需要重新启动")
					stop()
					return
				}
			}
		}
	}()
	go func() {
		defer close(stopped)
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		_ = site.Shutdown(shutdown)
	}()
	log.Printf("监听 %s", *listen)
	if *cert != "" {
		err = site.ListenAndServeTLS(*cert, *key)
	} else {
		err = site.ListenAndServe()
	}
	stop()
	<-stopped
	s.workers.Wait()
	s.services.Wait()
	select {
	case failure := <-storeFailure:
		return failure
	default:
	}
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
