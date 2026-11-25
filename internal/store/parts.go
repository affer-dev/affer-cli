package store

import (
	"encoding/json"
	"fmt"

	"github.com/affer-dev/affer/internal/schema"
)

// marshalPart JSON-encodes a schema.Part for storage in parts.data.
func marshalPart(p schema.Part) (string, error) {
	b, err := json.Marshal(p)
	if err != nil {
		return "", fmt.Errorf("store: marshal part %s: %w", p.ID, err)
	}
	return string(b), nil
}

// unmarshalPart decodes parts.data back into a schema.Part.
func unmarshalPart(id, data string) (schema.Part, error) {
	var p schema.Part
	if err := json.Unmarshal([]byte(data), &p); err != nil {
		return p, fmt.Errorf("store: unmarshal part %s: %w", id, err)
	}
	if p.ID == "" {
		p.ID = id
	}
	return p, nil
}
