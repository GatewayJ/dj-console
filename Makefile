.DEFAULT_GOAL := build
GO ?= go
DOCKER ?= docker
IMAGE ?= dj-console:local
JUICEFS_CLI ?= $(if $(wildcard bin/juicefs),$(abspath bin/juicefs),juicefs)
CONFIG ?= console.json
OUTPUT ?= bin/juicefs-console
TAGS = nowebdav,nosqlite,nogspt,nogateway,nocos,nobos,nohdfs,noibmcos,noobs,nooss,noqingstor,nosftp,noswift,noazure,nogs,noufile,nob2,nonfs,nodragonfly,nomysql,notikv,nobadger,noetcd,nocifs,nostorj,noqiniu,notos,noks3
.PHONY: build frontend cli backend image test smoke smoke-lifecycle smoke-ui smoke-monitor smoke-rpc smoke-scale benchmark-rpc run
frontend/node_modules/.installed: frontend/package.json frontend/package-lock.json
	npm --prefix frontend ci --ignore-scripts --no-audit --no-fund
	@touch $@
frontend: frontend/node_modules/.installed
	npm --prefix frontend run build
CLI_OUTPUT ?= bin/juicefs
CLI_TAGS ?=
cli:
	PYTHONDONTWRITEBYTECODE=1 python3 juicefs/build.py --go "$(GO)" --tags "$(strip $(CLI_TAGS))" --output "$(CLI_OUTPUT)"

build: frontend cli
	$(MAKE) backend

backend:
	$(GO) build -trimpath -tags "$(TAGS)" $(if $(LDFLAGS),-ldflags "$(LDFLAGS)") -o "$(OUTPUT)" .

image:
	$(DOCKER) build $(if $(PLATFORM),--platform "$(PLATFORM)") --tag "$(IMAGE)" .

test: frontend
	PYTHONDONTWRITEBYTECODE=1 python3 juicefs/build.py --go "$(GO)" --tags "$(strip $(CLI_TAGS))" --test
	npm --prefix frontend test
	$(GO) test -tags "$(TAGS)" ./...
run: build
	"$(OUTPUT)" -config "$(CONFIG)" -juicefs "$(JUICEFS_CLI)"
smoke: build
	JUICEFS_CLI="$(JUICEFS_CLI)" python3 tests/smoke.py

smoke-lifecycle: build
	JUICEFS_CLI="$(JUICEFS_CLI)" python3 -B tests/volume_lifecycle.py

smoke-ui: build
	JUICEFS_BROWSER_SMOKE=1 JUICEFS_CLI="$(JUICEFS_CLI)" python3 tests/smoke.py

smoke-monitor: build
	JUICEFS_CLI="$(JUICEFS_CLI)" python3 -B tests/rpc_monitor.py

smoke-rpc: build
	JUICEFS_CLI="$(JUICEFS_CLI)" python3 tests/rpc_mount.py

smoke-scale: build
	GO="$(GO)" JUICEFS_CLI="$(JUICEFS_CLI)" python3 -B tests/rpc_scale.py

benchmark-rpc: build
	JUICEFS_CLI="$(JUICEFS_CLI)" python3 -B tests/rpc_benchmark.py
