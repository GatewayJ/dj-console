package jsonutil

import (
	"encoding/json"
	"errors"
	"io"
)

func Decode(r io.Reader, v any) error {
	d := json.NewDecoder(r)
	d.DisallowUnknownFields()
	if e := d.Decode(v); e != nil {
		return errors.New("请求格式无效")
	}
	if d.Decode(&struct{}{}) != io.EOF {
		return errors.New("请求包含多余的数据")
	}
	return nil
}
