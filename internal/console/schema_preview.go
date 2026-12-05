package console

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strconv"
	"time"

	"juicefs-console/internal/postgres"
)

type diagramTable struct {
	ID     string
	Fields [][]string
}

// Only relations described by the embedded diagram can be requested by the browser.
var previewTables = func() map[string]diagramTable {
	var model struct {
		Console diagramTable
		Tables  []diagramTable
	}
	if err := json.Unmarshal(schemaModel, &model); err != nil {
		panic(err)
	}
	out := map[string]diagramTable{"session": {ID: "session", Fields: [][]string{{"sid", "bigint", "PK"}, {"heartbeat", "bigint", ""}, {"info", "bytea", ""}}}}
	for _, t := range append(model.Tables, model.Console) {
		out[t.ID] = t
	}
	return out
}()

func (s *server) previewSource(w http.ResponseWriter, r *http.Request) (postgres.Login, postgres.PreviewTable, bool) {
	q := r.URL.Query()
	model, ok := previewTables[r.PathValue("table")]
	if !ok {
		problem(w, 404, "请选择 ER 图中的表")
		return postgres.Login{}, postgres.PreviewTable{}, false
	}
	login := s.stateConfig.Login()
	table := postgres.PreviewTable{Name: s.stateConfig.Table, Schema: s.stateConfig.Schema, Fields: model.Fields}
	if model.ID != "console-catalog" {
		p, err := s.lookup(q.Get("volume"))
		if err != nil {
			problem(w, 404, "请选择已登记的文件系统")
			return postgres.Login{}, postgres.PreviewTable{}, false
		}
		address, name, err := postgres.VolumeTable(p.MetaURL, model.ID)
		if err != nil {
			problem(w, 400, err.Error())
			return postgres.Login{}, postgres.PreviewTable{}, false
		}
		pw := p.Auth.Password
		if pw == "" {
			pw = os.Getenv(p.MetaPasswordEnv)
		}
		login = postgres.Login{URL: address, Password: pw}
		table.Name, table.Schema = name, ""
	}
	return login, table, true
}

func (s *server) previewTable(w http.ResponseWriter, r *http.Request) {
	login, table, ok := s.previewSource(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	offset := 0
	if q.Has("offset") {
		n, err := strconv.Atoi(q.Get("offset"))
		if err != nil || n < 0 || n > 1000000 || n%postgres.PreviewPageSize != 0 {
			problem(w, 400, "分页位置无效")
			return
		}
		offset = n
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	page, err := login.Preview(ctx, table, offset)
	if errors.Is(err, postgres.ErrTableAbsent) {
		problem(w, 404, err.Error())
		return
	}
	if err != nil {
		problem(w, 422, "读取数据失败，请检查数据库连接、表结构和读取权限")
		return
	}
	respond(w, 200, page)
}

func (s *server) previewCell(w http.ResponseWriter, r *http.Request) {
	login, table, ok := s.previewSource(w, r)
	if !ok {
		return
	}
	var req postgres.CellRequest
	if !body(w, r, &req) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	page, err := login.Cell(ctx, table, req)
	switch {
	case err == nil:
		respond(w, 200, page)
	case errors.Is(err, postgres.ErrCellRequest):
		problem(w, 400, err.Error())
	case errors.Is(err, postgres.ErrCellMissing):
		problem(w, 404, err.Error())
	case errors.Is(err, postgres.ErrCellChanged):
		problem(w, 409, err.Error())
	default:
		problem(w, 422, "无法读取字段，请刷新表格并检查读取权限")
	}
}
