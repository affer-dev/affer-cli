package config

import (
	"encoding/json"

	"github.com/affer-dev/affer/internal/schema"
)

func parseJSONC(data []byte) (*schema.Node, error) {
	return schema.ParseJSONC(string(data))
}

const kindString = schema.KindString

func jsonQuote(s string) (string, error) {
	b, err := json.Marshal(s)
	return string(b), err
}

func jsonMarshal(v any) ([]byte, error) { return json.Marshal(v) }

func jsonUnmarshalInto(data []byte, dst any) error { return json.Unmarshal(data, dst) }
